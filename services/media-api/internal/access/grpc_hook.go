package access

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/url"
	"os"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"github.com/aittacms/services/services/media-api/internal/access/hookpb"
)

type GRPCContextHook struct {
	connection *grpc.ClientConn
	client     hookpb.MediaContextHookClient
}

func NewGRPCContextHook(raw string, tlsCfg TLSConfig) (*GRPCContextHook, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "grpc" && u.Scheme != "grpcs") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, fmt.Errorf("invalid context hook endpoint")
	}
	var transport credentials.TransportCredentials
	if u.Scheme == "grpc" {
		if tlsCfg.CAFile != "" || tlsCfg.ServerName != "" || tlsCfg.ClientCertFile != "" || tlsCfg.ClientKeyFile != "" {
			return nil, fmt.Errorf("tls config requires grpcs")
		}
		transport = insecure.NewCredentials()
	} else {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: tlsCfg.ServerName}
		if tlsCfg.CAFile != "" {
			pem, readErr := os.ReadFile(tlsCfg.CAFile)
			if readErr != nil {
				return nil, readErr
			}
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("invalid ca")
			}
			cfg.RootCAs = roots
		}
		if (tlsCfg.ClientCertFile == "") != (tlsCfg.ClientKeyFile == "") {
			return nil, fmt.Errorf("client cert/key must be paired")
		}
		if tlsCfg.ClientCertFile != "" {
			cert, certErr := tls.LoadX509KeyPair(tlsCfg.ClientCertFile, tlsCfg.ClientKeyFile)
			if certErr != nil {
				return nil, certErr
			}
			cfg.Certificates = []tls.Certificate{cert}
		}
		transport = credentials.NewTLS(cfg)
	}
	conn, err := grpc.NewClient(u.Host, grpc.WithTransportCredentials(transport))
	if err != nil {
		return nil, fmt.Errorf("create context hook client: %w", err)
	}
	return &GRPCContextHook{connection: conn, client: hookpb.NewMediaContextHookClient(conn)}, nil
}

func (h *GRPCContextHook) Close() error { return h.connection.Close() }

func (h *GRPCContextHook) ResolveContext(ctx context.Context, req Request) (Response, error) {
	callCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	input := &hookpb.ResolveContextRequest{RequestId: req.RequestID, Transport: req.Transport, Action: req.Action}
	if req.UserCredential != "" {
		input.UserCredential = &req.UserCredential
	}
	if req.ResourceID != "" {
		input.ResourceId = &req.ResourceID
	}
	if req.RequestedContext != nil {
		input.RequestedContext = toProtoRequested(req.RequestedContext)
	}
	out, err := h.client.ResolveContext(callCtx, input)
	if err != nil {
		return Response{}, ErrHookUnavailable
	}
	response := Response{ReasonCode: value(out.ReasonCode)}
	switch out.Decision {
	case hookpb.HookDecision_HOOK_DECISION_RESOLVED:
		response.Decision, response.Context = Resolved, fromProtoResolved(out.Context)
	case hookpb.HookDecision_HOOK_DECISION_ABSTAIN:
		response.Decision = Abstain
	case hookpb.HookDecision_HOOK_DECISION_DENY:
		response.Decision = Deny
		return response, ErrHookDenied
	default:
		return Response{}, ErrHookUnavailable
	}
	return response, nil
}

func toProtoRequested(value *Context) *hookpb.RequestedContext {
	return &hookpb.RequestedContext{Owner: value.Owner, WorkspaceId: value.WorkspaceID, TenantId: value.TenantID, Actor: value.Actor, BusinessType: value.BusinessType, BusinessId: value.BusinessID}
}
func fromProtoResolved(value *hookpb.ResolvedContext) *Context {
	if value == nil {
		return &Context{}
	}
	return &Context{Owner: value.Owner, WorkspaceID: value.WorkspaceId, TenantID: value.TenantId, Actor: value.Actor, BusinessType: value.BusinessType, BusinessID: value.BusinessId}
}
func value(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
