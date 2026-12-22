// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"os"

	tracecollectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

type GRPCTarget struct {
	Endpoint        string `json:"endpoint,omitempty"`
	Insecure        bool   `json:"insecure,omitempty"`
	HeadersFile     string `json:"headers_file,omitempty"`
	CAFile          string `json:"ca_file,omitempty"`
	CertificateFile string `json:"certificate_file,omitempty"`
	KeyFile         string `json:"key_file,omitempty"`
}

func grpcCredentials(target GRPCTarget) (credentials.TransportCredentials, error) {
	host, _, err := net.SplitHostPort(target.Endpoint)
	if err != nil || host == "" {
		return nil, errors.New("gRPC endpoint must be host:port")
	}
	if target.Insecure {
		ip := net.ParseIP(host)
		if (host != "localhost" && (ip == nil || !ip.IsLoopback())) || target.CAFile != "" || target.CertificateFile != "" || target.KeyFile != "" {
			return nil, errors.New("plaintext gRPC is allowed only on loopback without TLS files")
		}
		return insecure.NewCredentials(), nil
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
	if target.CAFile != "" {
		data, err := ReadFile(target.CAFile, 1<<20)
		if err != nil {
			return nil, err
		}
		config.RootCAs = x509.NewCertPool()
		if !config.RootCAs.AppendCertsFromPEM(data) {
			return nil, errors.New("invalid CA file")
		}
	}
	certificates, err := clientCertificates(target)
	if err != nil {
		return nil, err
	}
	config.Certificates = certificates
	return credentials.NewTLS(config), nil
}

func clientCertificates(target GRPCTarget) ([]tls.Certificate, error) {
	if (target.CertificateFile == "") != (target.KeyFile == "") {
		return nil, errors.New("gRPC client certificate and key must be supplied together")
	}
	if target.KeyFile == "" {
		return nil, nil
	}
	info, err := os.Stat(target.KeyFile)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("gRPC client key file must be private")
	}
	certPEM, err := ReadFile(target.CertificateFile, 1<<20)
	if err != nil {
		return nil, err
	}
	keyPEM, err := ReadFile(target.KeyFile, 1<<20)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, errors.New("invalid gRPC client certificate/key")
	}
	return []tls.Certificate{cert}, nil
}

func sendGRPC(ctx context.Context, target GRPCTarget, probe Probe) error {
	transport, err := grpcCredentials(target)
	if err != nil {
		return err
	}
	values, err := headers(target.HeadersFile)
	if err != nil {
		return err
	}
	client, err := grpc.NewClient("passthrough:///"+target.Endpoint, grpc.WithTransportCredentials(transport), grpc.WithNoProxy(), grpc.WithDisableRetry(), grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(MaxSurfaceBytes)))
	if err != nil {
		return errors.New("cannot create gRPC client")
	}
	defer client.Close()
	// The export's acknowledgement, not transport shutdown, determines success.
	md := metadata.New(values)
	response, err := tracecollectorpb.NewTraceServiceClient(client).Export(metadata.NewOutgoingContext(ctx, md), probe.Request())
	if err != nil {
		return errors.New("OTLP/gRPC export failed")
	}
	if response.PartialSuccess != nil && (response.PartialSuccess.RejectedSpans != 0 || response.PartialSuccess.ErrorMessage != "") {
		return errors.New("collector did not fully accept the canary")
	}
	return nil
}
