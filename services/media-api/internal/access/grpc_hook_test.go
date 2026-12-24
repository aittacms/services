package access

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"github.com/aittacms/services/services/media-api/internal/access/hookpb"
)

type testHookServer struct{ hookpb.UnimplementedMediaContextHookServer }
func (testHookServer) ResolveContext(_ context.Context, request *hookpb.ResolveContextRequest) (*hookpb.ResolveContextResponse, error) {
	if request.GetAction() != "media.folders.post" || request.GetUserCredential() != "Bearer project" { return &hookpb.ResolveContextResponse{}, nil }
	owner := "resolved-owner"
	return &hookpb.ResolveContextResponse{Decision: hookpb.HookDecision_HOOK_DECISION_RESOLVED, Context: &hookpb.ResolvedContext{Owner: &owner}}, nil
}

func TestGRPCContextHookUsesProtobufContract(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Skipf("loopback listener unavailable: %v", err) }
	server := grpc.NewServer()
	hookpb.RegisterMediaContextHookServer(server, testHookServer{})
	go server.Serve(listener)
	t.Cleanup(func() { server.Stop(); listener.Close() })
	hook, err := NewGRPCContextHook("grpc://"+listener.Addr().String(), TLSConfig{})
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { hook.Close() })
	response, err := hook.ResolveContext(context.Background(), Request{Action: "media.folders.post", UserCredential: "Bearer project"})
	if err != nil || response.Decision != Resolved || response.Context == nil || response.Context.Owner == nil || *response.Context.Owner != "resolved-owner" { t.Fatalf("response=%+v err=%v", response, err) }
}
