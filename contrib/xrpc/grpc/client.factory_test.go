package grpc

import "testing"

func TestValidateCompressor(t *testing.T) {
	tests := []struct {
		name       string
		compressor string
		wantErr    bool
	}{
		{name: "empty compressor", compressor: "", wantErr: false},
		{name: "registered snappy", compressor: Snappy, wantErr: false},
		{name: "unknown compressor", compressor: "unknown", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateCompressor(tt.compressor)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateCompressor(%q) error = %v, wantErr %v", tt.compressor, err, tt.wantErr)
			}
		})
	}
}
