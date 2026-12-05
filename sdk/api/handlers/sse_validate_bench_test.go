package handlers

import "testing"

func BenchmarkValidateSSEDataJSON(b *testing.B) {
	chunk := []byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"streaming payload text\"}\n\nevent: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"second line payload\"}\n\n")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := validateSSEDataJSON(chunk); err != nil {
			b.Fatalf("unexpected error: %v", err)
		}
	}
}
