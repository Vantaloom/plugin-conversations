package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"connectrpc.com/connect"

	networkproxyv1 "vantaloom.dev/proto/gen/vantaloom/plugins/network_proxy/v1"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

func loadOrCreateMasterKey(keyPath string) ([]byte, error) {
	raw, err := os.ReadFile(keyPath)
	if err == nil {
		decoded, dErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if dErr != nil {
			return nil, fmt.Errorf("corrupt master.key at %s: invalid base64 (%w)", keyPath, dErr)
		}
		if len(decoded) != 32 {
			return nil, fmt.Errorf("corrupt master.key at %s: expected 32 bytes, got %d bytes", keyPath, len(decoded))
		}
		return decoded, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read master.key at %s: %w", keyPath, err)
	}

	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	if err := adapterkit.WritePrivateFile(keyPath, []byte(base64.StdEncoding.EncodeToString(key))); err != nil {
		return nil, err
	}
	return key, nil
}

func (h *Handler) encryptSecret(plain string) (string, error) {
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return "", nil
	}
	if len(h.masterKey) != 32 {
		return "", errors.New("acp-host master key is not initialized")
	}
	block, err := aes.NewCipher(h.masterKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (h *Handler) decryptSecret(cipherB64 string) (string, error) {
	cipherB64 = strings.TrimSpace(cipherB64)
	if cipherB64 == "" {
		return "", nil
	}
	if len(h.masterKey) != 32 {
		return "", errors.New("acp-host master key is not initialized")
	}
	raw, err := base64.StdEncoding.DecodeString(cipherB64)
	if err != nil {
		return "", fmt.Errorf("invalid encrypted secret encoding: %w", err)
	}
	block, err := aes.NewCipher(h.masterKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("corrupt encrypted secret: truncated nonce")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt stored secret failed: %w", err)
	}
	return string(pt), nil
}

func maskSecretKey(plain string) string {
	s := strings.TrimSpace(plain)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "••••"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

// resolveOutboundProxyURL resolves a configured `ProxyId` into a local HTTP proxy URL.
// FAIL-CLOSED: If a non-empty, non-"direct" `ProxyId` is configured and `proxyClient` is unavailable
// or `ResolveLocalProxyEndpoint` fails, this returns an error to abort launch rather than leaking host IP!
func (h *Handler) resolveOutboundProxyURL(ctx context.Context, proxyID string) (string, error) {
	pid := strings.TrimSpace(proxyID)
	if pid == "" {
		return "", nil
	}
	if strings.EqualFold(pid, "direct") {
		return "direct", nil
	}
	if h.proxyClient == nil {
		return "", fmt.Errorf("outbound proxy %q is configured, but network.proxy service is unavailable (aborting launch to prevent real IP leak)", pid)
	}
	pCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	res, err := h.proxyClient.ResolveLocalProxyEndpoint(pCtx, connect.NewRequest(&networkproxyv1.ResolveLocalProxyEndpointRequest{
		ProxyId: pid,
	}))
	if err != nil {
		return "", fmt.Errorf("resolve outbound proxy %q failed: %w", pid, err)
	}
	if res.Msg.GetDirect() {
		return "direct", nil
	}
	endpoint := strings.TrimSpace(res.Msg.GetHttpProxyUrl())
	if endpoint == "" {
		return "", fmt.Errorf("outbound proxy %q resolved to an empty proxy URL (aborting launch to prevent real IP leak)", pid)
	}
	return endpoint, nil
}
