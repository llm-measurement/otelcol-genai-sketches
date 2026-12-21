// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
	tracecollectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

// MarshalTraceJSON uses the Collector's OTLP codec: trace and span IDs are hex,
// unlike generic protobuf JSON's base64 bytes representation.
func MarshalTraceJSON(request *tracecollectorpb.ExportTraceServiceRequest) ([]byte, error) {
	data, err := proto.Marshal(request)
	if err != nil {
		return nil, err
	}
	value := ptraceotlp.NewExportRequest()
	if err := value.UnmarshalProto(data); err != nil {
		return nil, err
	}
	return value.MarshalJSON()
}

func parseTraceJSON(data []byte) (*tracecollectorpb.ExportTraceServiceRequest, error) {
	value := ptraceotlp.NewExportRequest()
	if err := value.UnmarshalJSON(data); err != nil {
		return nil, err
	}
	encoded, err := value.MarshalProto()
	if err != nil {
		return nil, err
	}
	var request tracecollectorpb.ExportTraceServiceRequest
	if err := proto.Unmarshal(encoded, &request); err != nil {
		return nil, err
	}
	return &request, nil
}
