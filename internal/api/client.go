package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultAttempts = 4
	defaultBackoff  = 300 * time.Millisecond
)

type Config struct {
	BaseURL string
	Timeout time.Duration
}

type Client struct {
	baseURL string
	headers map[string]string
	http    *http.Client
}

type UploadResponse struct {
	Identifier string `json:"identifier"`
	Message    string `json:"message"`
	Success    bool   `json:"success"`
}

type ProgressResponse struct {
	Identifier string `json:"identifier"`
	Stage      string `json:"stage"`
	Success    bool   `json:"success"`
}

type ViewResponse struct {
	Success       bool           `json:"success"`
	EditorContent *EditorContent `json:"editor_content"`
}

type EditorContent struct {
	FileRawPython *FileRawPython `json:"file_raw_python"`
}

type FileRawPython struct {
	DecompilationSuccessful bool   `json:"decompilation_successful"`
	EditorContent           string `json:"editor_content"`
}

type statusError struct {
	code int
	body string
}

func (e statusError) Error() string {
	if e.body == "" {
		return fmt.Sprintf("HTTP %d", e.code)
	}
	return fmt.Sprintf("HTTP %d: %s", e.code, e.body)
}

func NewClient(cfg Config) *Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &Client{
		baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		headers: map[string]string{
			"User-Agent": "pylingual-cli",
			"Accept":     "*/*",
		},
		http: &http.Client{Timeout: timeout},
	}
}

func (c *Client) Upload(ctx context.Context, path string) (*UploadResponse, error) {
	form, contentType, err := uploadForm(path)
	if err != nil {
		return nil, err
	}

	var out *UploadResponse
	err = retry(ctx, func() error {
		resp, err := c.uploadOnce(ctx, form, contentType)
		if err != nil {
			return err
		}
		out = resp
		return nil
	})
	return out, err
}

func (c *Client) Poll(ctx context.Context, identifier string) (*ProgressResponse, error) {
	return doGet[ProgressResponse](c, ctx, "get_progress", identifier)
}

func (c *Client) Fetch(ctx context.Context, identifier string) (*ViewResponse, error) {
	return doGet[ViewResponse](c, ctx, "view_chimera", identifier)
}

func doGet[T any](c *Client, ctx context.Context, path, identifier string) (*T, error) {
	var out *T
	err := retry(ctx, func() error {
		reqURL := fmt.Sprintf("%s/%s?identifier=%s", c.baseURL, path, url.QueryEscape(identifier))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if err != nil {
			return err
		}
		c.applyHeaders(req)
		resp, err := c.http.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		out, err = decodeResponse[T](resp, path)
		return err
	})
	return out, err
}

func uploadForm(path string) ([]byte, string, error) {
	filename := filepath.Base(path)

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	fileWriter, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return nil, "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	if _, err := io.Copy(fileWriter, file); err != nil {
		return nil, "", err
	}
	if err := writer.WriteField("fileName", filename); err != nil {
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}

	return buf.Bytes(), writer.FormDataContentType(), nil
}

func (c *Client) uploadOnce(ctx context.Context, form []byte, contentType string) (*UploadResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/upload", bytes.NewReader(form))
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", contentType)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	decoded, err := decodeResponse[UploadResponse](resp, "upload")
	if err != nil {
		return nil, err
	}
	if decoded.Identifier == "" {
		return nil, fmt.Errorf("upload response missing identifier")
	}
	return decoded, nil
}

// decodeResponse also checks the success field, since the API can report
// failures with HTTP 200.
func decodeResponse[T any](resp *http.Response, endpoint string) (*T, error) {
	if err := checkStatus(resp); err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var result struct {
		Message string `json:"message"`
		Success bool   `json:"success"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	if !result.Success {
		if message := strings.TrimSuffix(result.Message, "."); message != "" {
			return nil, errors.New(message)
		}
		return nil, fmt.Errorf("%s failed", endpoint)
	}

	var decoded T
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, err
	}
	return &decoded, nil
}

func (c *Client) applyHeaders(req *http.Request) {
	for key, value := range c.headers {
		req.Header.Set(key, value)
	}
}

func checkStatus(resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return statusError{code: resp.StatusCode, body: strings.TrimSpace(string(body))}
}

func retry(ctx context.Context, fn func() error) error {
	var last error
	for attempt := 1; attempt <= defaultAttempts; attempt++ {
		err := fn()
		if err == nil {
			return nil
		}
		last = err
		if ctx.Err() != nil || !isTransient(err) || attempt == defaultAttempts {
			return err
		}

		delay := defaultBackoff * time.Duration(1<<(attempt-1))
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return fmt.Errorf("retry cancelled: %w", ctx.Err())
		}
	}
	return last
}

func isTransient(err error) bool {
	var status statusError
	if errors.As(err, &status) {
		return status.code == http.StatusTooManyRequests || status.code >= 500
	}
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.ErrUnexpectedEOF)
}
