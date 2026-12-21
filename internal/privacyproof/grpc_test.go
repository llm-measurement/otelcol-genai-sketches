// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	tracecollectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
)

type probeSink struct {
	tracecollectorpb.UnimplementedTraceServiceServer
	received chan *tracecollectorpb.ExportTraceServiceRequest
}

func (s *probeSink) Export(_ context.Context, request *tracecollectorpb.ExportTraceServiceRequest) (*tracecollectorpb.ExportTraceServiceResponse, error) {
	s.received <- request
	return &tracecollectorpb.ExportTraceServiceResponse{}, nil
}

func TestGRPCProbeAndTransportGuards(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	defer server.Stop()
	sink := &probeSink{received: make(chan *tracecollectorpb.ExportTraceServiceRequest, 1)}
	tracecollectorpb.RegisterTraceServiceServer(server, sink)
	go func() { _ = server.Serve(listener) }()
	probe, err := NewProbe()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := sendGRPC(ctx, GRPCTarget{Endpoint: listener.Addr().String(), Insecure: true}, probe); err != nil {
		t.Fatal(err)
	}
	if req := <-sink.received; !bytes.Equal(req.ResourceSpans[0].ScopeSpans[0].Spans[0].TraceId, probe.TraceID) {
		t.Fatal("probe identity lost")
	}
	for _, target := range []GRPCTarget{{Endpoint: "example.invalid:4317", Insecure: true}, {Endpoint: "dns:///example.invalid:4317"}, {Endpoint: "localhost:4317", Insecure: true, CAFile: "unused"}, {Endpoint: "localhost:4317", KeyFile: "missing"}} {
		if _, err := grpcCredentials(target); err == nil {
			t.Fatal("invalid gRPC transport accepted", target)
		}
	}
}
