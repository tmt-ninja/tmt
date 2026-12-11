package wire

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	_ "github.com/tmt-ninja/tmt/go/internal/wire/gen/tmt/identity/v1"
	_ "github.com/tmt-ninja/tmt/go/internal/wire/gen/tmt/wire/v1"
)

// vector is one contracts/proto/vectors file: a method's request and
// response in proto3 JSON, as both the Go and the TypeScript side read it.
type vector struct {
	Method   string          `json:"method"`
	Request  json.RawMessage `json:"request"`
	Response json.RawMessage `json:"response"`
}

// TestVectorsRoundTripThroughTheGeneratedMessages decodes every vector with
// the generated descriptors, rejecting unknown fields, and requires the
// re-encoded proto3 JSON to equal the vector byte for byte (whitespace
// aside): field names and order, omitted defaults and int64-as-string.
func TestVectorsRoundTripThroughTheGeneratedMessages(t *testing.T) {
	files, err := filepath.Glob("../../../contracts/proto/vectors/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no vectors: %v", err)
	}
	methods := map[string]bool{}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var v vector
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&v); err != nil {
				t.Fatal(err)
			}
			method := findMethod(t, v.Method)
			methods[v.Method] = true
			roundTrip(t, "request", method.Input(), v.Request)
			roundTrip(t, "response", method.Output(), v.Response)
		})
	}
	// Every generated method has at least one vector.
	protoregistry.GlobalFiles.RangeFiles(func(file protoreflect.FileDescriptor) bool {
		if !strings.HasPrefix(string(file.Package()), "tmt.") {
			return true
		}
		for i := 0; i < file.Services().Len(); i++ {
			service := file.Services().Get(i)
			for j := 0; j < service.Methods().Len(); j++ {
				name := string(service.FullName()) + "/" + string(service.Methods().Get(j).Name())
				if !methods[name] {
					t.Errorf("%s has no vector", name)
				}
			}
		}
		return true
	})
}

func findMethod(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	service, method, ok := strings.Cut(name, "/")
	if !ok {
		t.Fatalf("method %q is not <service>/<method>", name)
	}
	descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
	if err != nil {
		t.Fatal(err)
	}
	serviceDescriptor, ok := descriptor.(protoreflect.ServiceDescriptor)
	if !ok {
		t.Fatalf("%s is not a service", service)
	}
	methodDescriptor := serviceDescriptor.Methods().ByName(protoreflect.Name(method))
	if methodDescriptor == nil {
		t.Fatalf("%s has no method %s", service, method)
	}
	return methodDescriptor
}

func roundTrip(t *testing.T, side string, descriptor protoreflect.MessageDescriptor, raw json.RawMessage) {
	t.Helper()
	message := dynamicpb.NewMessage(descriptor)
	if err := (protojson.UnmarshalOptions{}).Unmarshal(raw, message); err != nil {
		t.Fatalf("%s: %v", side, err)
	}
	encoded, err := protojson.Marshal(message)
	if err != nil {
		t.Fatalf("%s: %v", side, err)
	}
	// Byte-exact after removing insignificant whitespace, which protojson
	// randomizes on purpose: same keys, same field order, same values.
	var want, got bytes.Buffer
	if err := json.Compact(&want, raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Compact(&got, encoded); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want.Bytes(), got.Bytes()) {
		t.Errorf("%s: vector %s, re-encoded %s", side, want.Bytes(), got.Bytes())
	}
}
