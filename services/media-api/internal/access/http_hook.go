package access

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

type TLSConfig struct{ CAFile, ServerName, ClientCertFile, ClientKeyFile string }
type HTTPContextHook struct {
	endpoint *url.URL
	client   *http.Client
	maxBody  int64
}

func NewHTTPContextHook(raw string, tlsCfg TLSConfig) (*HTTPContextHook, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid context hook endpoint")
	}
	if u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("invalid context hook endpoint")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{ServerName: tlsCfg.ServerName, MinVersion: tls.VersionTLS12}
	if u.Scheme == "http" && (tlsCfg.CAFile != "" || tlsCfg.ServerName != "" || tlsCfg.ClientCertFile != "" || tlsCfg.ClientKeyFile != "") {
		return nil, fmt.Errorf("tls config requires https")
	}
	if u.Scheme == "https" {
		if tlsCfg.CAFile != "" {
			pem, e := os.ReadFile(tlsCfg.CAFile)
			if e != nil {
				return nil, e
			}
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("invalid ca")
			}
			tr.TLSClientConfig.RootCAs = roots
		}
		if (tlsCfg.ClientCertFile == "") != (tlsCfg.ClientKeyFile == "") {
			return nil, fmt.Errorf("client cert/key must be paired")
		}
		if tlsCfg.ClientCertFile != "" {
			cert, e := tls.LoadX509KeyPair(tlsCfg.ClientCertFile, tlsCfg.ClientKeyFile)
			if e != nil {
				return nil, e
			}
			tr.TLSClientConfig.Certificates = []tls.Certificate{cert}
		}
	}
	return &HTTPContextHook{endpoint: u, client: &http.Client{Transport: tr, Timeout: 500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, maxBody: 1 << 20}, nil
}

func (h *HTTPContextHook) ResolveContext(ctx context.Context, req Request) (Response, error) {
	body, e := json.Marshal(req)
	if e != nil {
		return Response{}, ErrHookUnavailable
	}
	r, e := http.NewRequestWithContext(ctx, http.MethodPost, h.endpoint.String(), bytes.NewReader(body))
	if e != nil {
		return Response{}, ErrHookUnavailable
	}
	r.Header.Set("Content-Type", "application/json")
	resp, e := h.client.Do(r)
	if e != nil {
		return Response{}, ErrHookUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Response{}, ErrHookUnavailable
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, h.maxBody+1))
	if e != nil || int64(len(data)) > h.maxBody {
		return Response{}, ErrHookUnavailable
	}
	var out Response
	if json.Unmarshal(data, &out) != nil {
		return Response{}, ErrHookUnavailable
	}
	if out.Decision == Deny {
		return out, ErrHookDenied
	}
	if out.Decision != Resolved && out.Decision != Abstain {
		return Response{}, ErrHookUnavailable
	}
	return out, nil
}
