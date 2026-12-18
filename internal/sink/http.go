package sink

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func uploadClient(caFile string) (*http.Client, error) {
	var roots *x509.CertPool
	if caFile != "" {
		if !filepath.IsAbs(caFile) {
			return nil, badConfig
		}
		raw, err := readConfig(caFile, false)
		roots = x509.NewCertPool()
		if err != nil || !roots.AppendCertsFromPEM(raw) {
			return nil, badConfig
		}
	}

	return &http.Client{
		Transport: &http.Transport{
			DialContext:            (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
			TLSHandshakeTimeout:    5 * time.Second,
			ResponseHeaderTimeout:  20 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
			DisableKeepAlives:      true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

func setHeaders(req *http.Request, t *target, b Batch) {
	if t.credentials.Bearer != "" {
		req.Header.Set("Authorization", "Bearer "+t.credentials.Bearer)
	}
	req.Header.Set("Idempotency-Key", b.ID)
	req.Header.Set("X-ReadyRec-Digest", b.Digest)
	req.Header.Set("Accept", "application/json")
}

func writeParts(stream *multipart.Writer, dir string) error {
	for _, name := range []string{"manifest.json", "coverage.csv", "result.csv"} {
		part, err := stream.CreateFormFile(name, name)
		if err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		_, err = io.Copy(part, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return stream.Close()
}

// 同一交付只发一次 POST。响应超时或重定向都不代表未提交，不能重新上传。
func (r *Registry) upload(ctx context.Context, t *target, dir string, b Batch) (string, error) {
	reader, writer := io.Pipe()
	defer reader.Close()
	form := multipart.NewWriter(writer)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.credentials.Origin+t.Path, reader)
	if err != nil {
		return "", ErrRejected
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	manifest, err := checksum(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return "", ErrRejected
	}
	setHeaders(req, t, b)
	req.Header.Set("X-ReadyRec-Manifest-SHA256", manifest)
	done := make(chan error, 1)
	go func() {
		err := writeParts(form, dir)
		writer.CloseWithError(err)
		done <- err
	}()
	response, err := t.client.Do(req)
	reader.Close()
	writeErr := <-done
	if err != nil {
		return "", errUnknown
	}
	defer response.Body.Close()
	if writeErr != nil {
		return "", errUnknown
	}
	if response.StatusCode == 200 || response.StatusCode == 201 {
		return checkResponse(response.Body, b)
	}
	if response.StatusCode != 202 {
		return "", errUnknown
	}
	response.Body.Close()
	for i := 0; i < 5; i++ {
		select {
		case <-ctx.Done():
			return "", errUnknown
		case <-time.After(time.Duration(1<<i) * 250 * time.Millisecond):
		}
		receipt, err := r.receipt(ctx, t, b)
		if err == nil {
			return receipt, nil
		}
	}
	return "", errUnknown
}

func (r *Registry) receipt(ctx context.Context, t *target, b Batch) (string, error) {
	endpoint := t.credentials.Origin + strings.TrimSuffix(t.Path, "/") + "/" + b.ID
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", errUnknown
	}
	setHeaders(req, t, b)
	response, err := t.client.Do(req)
	if err != nil {
		return "", errUnknown
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return "", errUnknown
	}
	return checkResponse(response.Body, b)
}

func checkResponse(body io.Reader, b Batch) (string, error) {
	var ack struct {
		ID      string `json:"delivery_id"`
		Status  string `json:"status"`
		Rows    int    `json:"row_count"`
		Digest  string `json:"digest"`
		Receipt string `json:"receipt"`
	}
	raw, err := io.ReadAll(io.LimitReader(body, 16385))
	if err != nil || len(raw) > 16384 {
		return "", errUnknown
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&ack) != nil || dec.Decode(new(any)) != io.EOF || ack.ID != b.ID || ack.Status != "committed" || ack.Rows != b.Rows || ack.Digest != b.Digest || !safeReceipt.MatchString(ack.Receipt) {
		return "", errUnknown
	}
	return ack.Receipt, nil
}
