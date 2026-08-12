package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const defaultCaptureMaxBodyBytes int64 = 1024 * 1024

var (
	captureConfigOnce sync.Once
	captureConfig     captureLogConfig
	captureWriteMu    sync.Mutex
)

type captureLogConfig struct {
	Enabled        bool
	Dir            string
	PathPrefixes   []string
	MaxBodyBytes   int64
	IncludeHeaders bool
}

type captureLogEntry struct {
	Timestamp         string      `json:"ts"`
	RequestID         string      `json:"request_id,omitempty"`
	Method            string      `json:"method"`
	Path              string      `json:"path"`
	RawQuery          string      `json:"raw_query,omitempty"`
	Status            int         `json:"status"`
	DurationMS        int64       `json:"duration_ms"`
	ClientIP          string      `json:"client_ip,omitempty"`
	RequestHeaders    http.Header `json:"request_headers,omitempty"`
	ResponseHeaders   http.Header `json:"response_headers,omitempty"`
	RequestBody       any         `json:"request_body,omitempty"`
	ResponseBody      any         `json:"response_body,omitempty"`
	RequestTruncated  bool        `json:"request_truncated,omitempty"`
	ResponseTruncated bool        `json:"response_truncated,omitempty"`
	ReadError         string      `json:"read_error,omitempty"`
}

type captureResponseWriter struct {
	gin.ResponseWriter
	buf       bytes.Buffer
	maxBytes  int64
	truncated bool
}

func (w *captureResponseWriter) Write(data []byte) (int, error) {
	w.capture(data)
	return w.ResponseWriter.Write(data)
}

func (w *captureResponseWriter) WriteString(data string) (int, error) {
	w.capture([]byte(data))
	return w.ResponseWriter.WriteString(data)
}

func (w *captureResponseWriter) capture(data []byte) {
	if w.maxBytes <= 0 || len(data) == 0 {
		return
	}
	remaining := w.maxBytes - int64(w.buf.Len())
	if remaining <= 0 {
		w.truncated = true
		return
	}
	if int64(len(data)) > remaining {
		_, _ = w.buf.Write(data[:remaining])
		w.truncated = true
		return
	}
	_, _ = w.buf.Write(data)
}

func CaptureLog() gin.HandlerFunc {
	cfg := getCaptureLogConfig()
	if !cfg.Enabled {
		return func(c *gin.Context) { c.Next() }
	}
	return func(c *gin.Context) {
		if !capturePathMatches(c.Request.URL.Path, cfg.PathPrefixes) {
			c.Next()
			return
		}

		start := time.Now()
		requestBody, requestTruncated, readErr := readAndRestoreRequestBody(c, cfg.MaxBodyBytes)
		writer := &captureResponseWriter{ResponseWriter: c.Writer, maxBytes: cfg.MaxBodyBytes}
		c.Writer = writer

		c.Next()

		entry := captureLogEntry{
			Timestamp:         start.Format(time.RFC3339Nano),
			Method:            c.Request.Method,
			Path:              c.Request.URL.Path,
			RawQuery:          c.Request.URL.RawQuery,
			Status:            c.Writer.Status(),
			DurationMS:        time.Since(start).Milliseconds(),
			ClientIP:          c.ClientIP(),
			RequestBody:       bodyForJSON(requestBody),
			ResponseBody:      bodyForJSON(writer.buf.Bytes()),
			RequestTruncated:  requestTruncated,
			ResponseTruncated: writer.truncated,
		}
		if v, ok := c.Get(common.RequestIdKey); ok {
			if requestID, ok := v.(string); ok {
				entry.RequestID = requestID
			}
		}
		if readErr != nil {
			entry.ReadError = readErr.Error()
		}
		if cfg.IncludeHeaders {
			entry.RequestHeaders = sanitizeHeaders(c.Request.Header)
			entry.ResponseHeaders = sanitizeHeaders(c.Writer.Header())
		}
		writeCaptureLog(cfg.Dir, entry)
	}
}

func getCaptureLogConfig() captureLogConfig {
	captureConfigOnce.Do(func() {
		prefixes := splitCSV(os.Getenv("CAPTURE_LOG_PATH_PREFIXES"))
		if len(prefixes) == 0 {
			prefixes = []string{"/v1/chat/completions", "/v1/responses", "/v1/messages", "/pg/chat/completions", "/v1beta/models"}
		}
		dir := os.Getenv("CAPTURE_LOG_DIR")
		if dir == "" {
			dir = filepath.Join(*common.LogDir, "capture")
		}
		maxBodyBytes := defaultCaptureMaxBodyBytes
		if raw := strings.TrimSpace(os.Getenv("CAPTURE_LOG_MAX_BODY_BYTES")); raw != "" {
			if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed >= 0 {
				maxBodyBytes = parsed
			}
		}
		captureConfig = captureLogConfig{
			Enabled:        os.Getenv("CAPTURE_LOG_ENABLED") == "true",
			Dir:            dir,
			PathPrefixes:   prefixes,
			MaxBodyBytes:   maxBodyBytes,
			IncludeHeaders: os.Getenv("CAPTURE_LOG_HEADERS") == "true",
		}
	})
	return captureConfig
}

func readAndRestoreRequestBody(c *gin.Context, maxBodyBytes int64) ([]byte, bool, error) {
	if c.Request.Body == nil {
		return nil, false, nil
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		return body, maxBodyBytes >= 0 && int64(len(body)) > maxBodyBytes, err
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	if maxBodyBytes >= 0 && int64(len(body)) > maxBodyBytes {
		return body[:maxBodyBytes], true, nil
	}
	return body, false, nil
}

func bodyForJSON(body []byte) any {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil
	}
	if json.Valid(trimmed) {
		return json.RawMessage(trimmed)
	}
	return string(body)
}

func writeCaptureLog(dir string, entry captureLogEntry) {
	if err := os.MkdirAll(dir, 0750); err != nil {
		common.SysError("failed to create capture log dir: " + err.Error())
		return
	}
	path := filepath.Join(dir, "capture-"+time.Now().Format("20060102")+".ndjson")
	line, err := common.Marshal(entry)
	if err != nil {
		common.SysError("failed to marshal capture log entry: " + err.Error())
		return
	}
	captureWriteMu.Lock()
	defer captureWriteMu.Unlock()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		common.SysError("failed to open capture log file: " + err.Error())
		return
	}
	defer file.Close()
	if _, err = file.Write(append(line, '\n')); err != nil {
		common.SysError("failed to write capture log entry: " + err.Error())
	}
}

func capturePathMatches(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func sanitizeHeaders(headers http.Header) http.Header {
	out := make(http.Header, len(headers))
	for key, values := range headers {
		if isSensitiveHeader(key) {
			out[key] = []string{"<redacted>"}
			continue
		}
		copied := make([]string, len(values))
		copy(copied, values)
		out[key] = copied
	}
	return out
}

func isSensitiveHeader(key string) bool {
	switch strings.ToLower(key) {
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "api-key":
		return true
	default:
		return false
	}
}
