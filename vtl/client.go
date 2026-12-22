package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const headerVtlFSMetaB64 = "X-Vtl-Fs-Meta-B64"

type vtlClient struct {
	baseURL string
	token   string
	httpCli *http.Client
}

type invokeRequest struct {
	ToolName  string         `json:"toolName"`
	Arguments map[string]any `json:"arguments"`
}

type fileChange struct {
	Path        string `json:"path"`
	NodeID      string `json:"nodeId,omitempty"`
	Kind        string `json:"kind,omitempty"`
	UnifiedDiff string `json:"unifiedDiff,omitempty"`
	Additions   uint32 `json:"additions,omitempty"`
	Deletions   uint32 `json:"deletions,omitempty"`
	MutationID  string `json:"mutationId,omitempty"`
}

type invokeResponse struct {
	ContentText string       `json:"contentText"`
	IsError     bool         `json:"isError,omitempty"`
	Changes     []fileChange `json:"changes,omitempty"`
}

type machineMount struct {
	Path     string `json:"path"`
	Label    string `json:"label,omitempty"`
	ReadOnly bool   `json:"readOnly,omitempty"`
}

type machineInfo struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	OS     string         `json:"os"`
	Shell  string         `json:"shell"`
	Online bool           `json:"online"`
	IsSelf bool           `json:"isSelf,omitempty"`
	Mounts []machineMount `json:"mounts,omitempty"`
}

type whoamiResponse struct {
	ConversationID     string        `json:"conversationId"`
	MachineID          string        `json:"machineId"`
	OS                 string        `json:"os"`
	AccessibleMachines []string      `json:"accessibleMachines"`
	Machines           []machineInfo `json:"machines"`
}

type fsEntry struct {
	Name          string `json:"name"`
	RelPath       string `json:"relPath,omitempty"`
	AbsPath       string `json:"absPath"`
	Type          string `json:"type"`
	TargetKind    string `json:"targetKind,omitempty"`
	SizeBytes     uint64 `json:"sizeBytes"`
	Mode          uint32 `json:"mode"`
	MtimeUnixMs   int64  `json:"mtimeUnixMs"`
	IsSymlink     bool   `json:"isSymlink,omitempty"`
	SymlinkTarget string `json:"symlinkTarget,omitempty"`
}

type fsStatResponse struct {
	Exists    bool     `json:"exists"`
	Entry     *fsEntry `json:"entry,omitempty"`
	SHA256Hex string   `json:"sha256Hex,omitempty"`
}

type fsLsResponse struct {
	AbsPath   string    `json:"absPath"`
	Truncated bool      `json:"truncated,omitempty"`
	Entries   []fsEntry `json:"entries"`
}

type fsWriteMeta struct {
	Machine           string `json:"machine,omitempty"`
	Path              string `json:"path"`
	Mode              uint32 `json:"mode,omitempty"`
	ExpectedSizeBytes uint64 `json:"expectedSizeBytes,omitempty"`
	ExpectedSHA256Hex string `json:"expectedSha256Hex,omitempty"`
}

type fsWriteResponse struct {
	ContentText string       `json:"contentText"`
	AbsPath     string       `json:"absPath,omitempty"`
	SizeBytes   uint64       `json:"sizeBytes"`
	SHA256Hex   string       `json:"sha256Hex,omitempty"`
	IsError     bool         `json:"isError,omitempty"`
	Changes     []fileChange `json:"changes,omitempty"`
}

func newVtlClientFromEnv(getenv func(string) string) (*vtlClient, error) {
	rawURL := strings.TrimRight(strings.TrimSpace(getenv("VTL_SESSION_URL")), "/")
	tok := strings.TrimSpace(getenv("VTL_SESSION_TOKEN"))
	if rawURL == "" || tok == "" {
		return nil, errors.New("vtl: missing VTL_SESSION_URL or VTL_SESSION_TOKEN (vtl must be invoked inside an active Vantaloom agent session)")
	}
	return &vtlClient{
		baseURL: rawURL,
		token:   tok,
		httpCli: &http.Client{Timeout: 30 * time.Minute},
	}, nil
}

func (c *vtlClient) postJSON(ctx context.Context, route string, in any, out any) error {
	payload, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+route, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.httpCli.Do(req)
	if err != nil {
		return fmt.Errorf("vtl loopback %s failed: %w", route, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("vtl loopback returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("vtl decode %s: %w", route, err)
	}
	return nil
}

func (c *vtlClient) invoke(ctx context.Context, toolName string, args map[string]any) (invokeResponse, error) {
	if args == nil {
		args = map[string]any{}
	}
	var out invokeResponse
	err := c.postJSON(ctx, "/vtl/v1/invoke", invokeRequest{ToolName: toolName, Arguments: args}, &out)
	return out, err
}

func (c *vtlClient) whoami(ctx context.Context) (whoamiResponse, error) {
	var out whoamiResponse
	err := c.postJSON(ctx, "/vtl/v1/whoami", map[string]any{}, &out)
	return out, err
}

func (c *vtlClient) fsStat(ctx context.Context, machine, path string, computeSHA256 bool) (fsStatResponse, error) {
	var out fsStatResponse
	err := c.postJSON(ctx, "/vtl/v1/fs/stat", map[string]any{
		"machine":       machine,
		"path":          path,
		"computeSha256": computeSHA256,
	}, &out)
	return out, err
}

func (c *vtlClient) fsLs(ctx context.Context, machine, path string, recursive bool, maxEntries uint32) (fsLsResponse, error) {
	var out fsLsResponse
	err := c.postJSON(ctx, "/vtl/v1/fs/ls", map[string]any{
		"machine":    machine,
		"path":       path,
		"recursive":  recursive,
		"maxEntries": maxEntries,
	}, &out)
	return out, err
}

func (c *vtlClient) fsStreamRead(ctx context.Context, machine, path string, offset, maxBytes uint64, dst io.Writer) error {
	payload, err := json.Marshal(map[string]any{
		"machine":  machine,
		"path":     path,
		"offset":   offset,
		"maxBytes": maxBytes,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/vtl/v1/fs/read", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.httpCli.Do(req)
	if err != nil {
		return fmt.Errorf("vtl loopback /vtl/v1/fs/read failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		return fmt.Errorf("vtl fs read: %s", strings.TrimSpace(string(body)))
	}
	buf := make([]byte, 64*1024)
	_, err = io.CopyBuffer(dst, resp.Body, buf)
	return err
}

func (c *vtlClient) fsStreamWrite(ctx context.Context, meta fsWriteMeta, src io.Reader) (fsWriteResponse, error) {
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return fsWriteResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/vtl/v1/fs/write", src)
	if err != nil {
		return fsWriteResponse{}, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set(headerVtlFSMetaB64, base64.StdEncoding.EncodeToString(metaJSON))

	resp, err := c.httpCli.Do(req)
	if err != nil {
		return fsWriteResponse{}, fmt.Errorf("vtl loopback /vtl/v1/fs/write failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return fsWriteResponse{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return fsWriteResponse{}, fmt.Errorf("vtl loopback returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out fsWriteResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return fsWriteResponse{}, fmt.Errorf("vtl decode /vtl/v1/fs/write: %w", err)
	}
	return out, nil
}

func printToolResult(res invokeResponse, stdout, stderr io.Writer) int {
	if res.IsError {
		msg := strings.TrimRight(res.ContentText, "\n")
		if msg != "" {
			fmt.Fprintln(stderr, msg)
		}
		return 1
	}
	if res.ContentText != "" {
		if strings.HasSuffix(res.ContentText, "\n") {
			fmt.Fprint(stdout, res.ContentText)
		} else {
			fmt.Fprintln(stdout, res.ContentText)
		}
	}
	return 0
}
