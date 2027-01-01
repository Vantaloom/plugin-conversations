package service

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/klauspost/compress/zstd"
	"vantaloom.dev/sdk/go/llmwire"
)

type directRequestMetadata struct {
	header, trailer http.Header
	query           string
	forceQuery      bool
	encoding        string
}

func newDirectHTTPClient(endpoint, proxy string) *http.Client {
	client := *llmwire.UpstreamHTTPClientForTarget(endpoint, proxy)
	transport := client.Transport.(*http.Transport).Clone()
	transport.DisableCompression = true
	client.Transport = transport
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}

func directRequestMetadataFrom(r *http.Request) directRequestMetadata {
	out := directRequestMetadata{
		header:     directEndToEndHeaders(r.Header, r.Header),
		trailer:    directEndToEndHeaders(r.Trailer, r.Header),
		query:      r.URL.RawQuery,
		forceQuery: r.URL.ForceQuery,
	}
	// Credentials and reserved Vantaloom headers are scoped to the incoming
	// hop. Payload digests no longer describe the policy-edited representation.
	for _, headers := range []http.Header{out.header, out.trailer} {
		for name := range headers {
			switch strings.ToLower(name) {
			case "authorization", "cookie", "x-api-key", "session_id",
				"content-length", "content-md5", "content-digest", "repr-digest", "digest":
				headers.Del(name)
			default:
				if strings.HasPrefix(strings.ToLower(name), "x-vantaloom-") {
					headers.Del(name)
				}
			}
		}
	}
	out.encoding = strings.Join(out.header.Values("Content-Encoding"), ",")
	return out
}

func (source directRequestMetadata) forGeneratedRequest() directRequestMetadata {
	source.header = source.header.Clone()
	source.header.Del("Idempotency-Key")
	source.header.Del("X-Idempotency-Key")
	// The original request trailers describe its own operation. Generated
	// focus and background requests have independent bodies and identities.
	source.trailer = nil
	return source
}

// Connection options apply to trailers as well as ordinary fields.
func directEndToEndHeaders(fields, connection http.Header) http.Header {
	hop := map[string]struct{}{
		"Connection": {}, "Proxy-Connection": {}, "Keep-Alive": {},
		"Proxy-Authenticate": {}, "Proxy-Authorization": {},
		"Te": {}, "Trailer": {}, "Transfer-Encoding": {}, "Upgrade": {}, "Host": {},
	}
	for _, field := range connection.Values("Connection") {
		for option := range strings.SplitSeq(field, ",") {
			hop[http.CanonicalHeaderKey(strings.TrimSpace(option))] = struct{}{}
		}
	}
	out := make(http.Header, len(fields))
	for name, values := range fields {
		name = http.CanonicalHeaderKey(name)
		if _, skip := hop[name]; !skip && name != "" {
			out[name] = slices.Clone(values)
		}
	}
	return out
}

func (b *directBinding) send(ctx context.Context, source directRequestMetadata, body []byte, segment string) (*http.Response, error) {
	target, err := url.JoinPath(b.endpoint, "responses")
	if err != nil {
		return nil, err
	}
	encoded, err := encodeDirectBody(body, source.encoding)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	if req.URL.RawQuery != "" && source.query != "" {
		req.URL.RawQuery += "&"
	}
	req.URL.RawQuery += source.query
	req.URL.ForceQuery = req.URL.ForceQuery || source.forceQuery
	if source.header != nil {
		req.Header = source.header.Clone()
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	if _, present := req.Header["User-Agent"]; !present {
		// An absent User-Agent must stay absent. Go otherwise supplies its own.
		req.Header["User-Agent"] = nil
	}
	req.Header.Set("Authorization", "Bearer "+b.upstreamKey)
	req.Header.Set("session_id", segment)
	req.GetBody = nil // An ambiguous upstream submission must not be replayed by Transport.
	if len(source.trailer) > 0 {
		req.Trailer = source.trailer.Clone()
		req.ContentLength = -1
	}
	return b.client.Do(req)
}

const directRejectionLimit = 64 << 10
const directRequestLimit = 32 << 20

var errDirectEncoding = errors.New("unsupported content encoding")

func encodeDirectBody(body []byte, encoding string) ([]byte, error) {
	var out bytes.Buffer
	var writer io.WriteCloser
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return body, nil
	case "zstd":
		return llmwire.CompressZstd(body)
	case "gzip", "x-gzip":
		writer = gzip.NewWriter(&out)
	case "deflate":
		writer = zlib.NewWriter(&out)
	default:
		return nil, errDirectEncoding
	}
	_, err := writer.Write(body)
	err = errors.Join(err, writer.Close())
	return out.Bytes(), err
}

func inspectDirectRejection(prefix []byte, encoding string) ([]byte, bool) {
	if len(prefix) > directRejectionLimit {
		return nil, false
	}
	decoded, err := directDecodedBody(bytes.NewReader(prefix), encoding)
	if err != nil {
		return nil, false
	}
	defer decoded.Close()
	raw, err := io.ReadAll(io.LimitReader(decoded, directRejectionLimit+1))
	return raw, err == nil && len(raw) <= directRejectionLimit
}

// Inspect a decoded copy while the original bytes keep flowing to the client.
func directDecodedBody(src io.Reader, encoding string) (io.ReadCloser, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return io.NopCloser(src), nil
	case "gzip", "x-gzip":
		return gzip.NewReader(src)
	case "deflate":
		return zlib.NewReader(src)
	case "zstd":
		decoder, err := zstd.NewReader(src, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
		if err != nil {
			return nil, err
		}
		return decoder.IOReadCloser(), nil
	default:
		return nil, errDirectEncoding
	}
}

type directResponseBody struct {
	io.Reader
	err error
}

// Decoders can stop at a frame boundary or report their own error. Keep a
// transport error visible when the relay switches back to the original reader.
func (r *directResponseBody) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

type directStreamWriter struct {
	http.ResponseWriter
	err error
}

func (w *directStreamWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	var n int
	n, w.err = w.ResponseWriter.Write(p)
	if w.err == nil {
		w.err = http.NewResponseController(w.ResponseWriter).Flush()
	}
	return n, w.err
}

func relayDirectResponse(w http.ResponseWriter, upstream *http.Response, body io.Reader, observe func([]byte)) {
	header := directEndToEndHeaders(upstream.Header, upstream.Header)
	switch upstream.StatusCode {
	case 301, 302, 303, 307, 308:
		// A redirect that the CLI follows would bypass the registered policy.
		header.Del("Location")
	}
	for _, name := range []string{"Content-Type", "Date"} {
		if _, present := header[name]; !present {
			header[name] = nil // Suppress server defaults for an absent upstream field.
		}
	}
	trailers := directEndToEndHeaders(upstream.Trailer, upstream.Header)
	if len(trailers) > 0 {
		// HTTP/1.1 needs chunked framing to send trailers.
		header.Del("Content-Length")
	}
	for name, values := range header {
		w.Header()[name] = values
	}
	for name := range trailers {
		w.Header().Add("Trailer", name)
	}
	w.WriteHeader(upstream.StatusCode)
	dst := &directStreamWriter{ResponseWriter: w}
	mediaType, _, _ := mime.ParseMediaType(upstream.Header.Get("Content-Type"))
	if mediaType == "text/event-stream" {
		if err := http.NewResponseController(w).Flush(); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
	if observe != nil {
		// Transfer continues even if an encoding or event cannot be inspected.
		if decoded, err := directDecodedBody(io.TeeReader(body, dst), directResponseEncoding(upstream)); err == nil {
			_ = llmwire.ReadSSEStream(decoded, llmwire.DefaultMaxSSEEventBytes, func(_ string, data []byte) error {
				observe(data)
				return nil
			})
			decoded.Close()
		}
	}
	if _, err := io.Copy(dst, body); err != nil || dst.err != nil {
		panic(http.ErrAbortHandler)
	}
	for name, values := range directEndToEndHeaders(upstream.Trailer, upstream.Header) {
		if _, declared := trailers[name]; !declared {
			name = http.TrailerPrefix + name
		}
		w.Header()[name] = values
	}
}

func directResponseEncoding(response *http.Response) string {
	return strings.Join(response.Header.Values("Content-Encoding"), ",")
}
