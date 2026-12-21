package hub

import "testing"

func TestSupportsProtectedVariables(t *testing.T) {
	tests := []struct {
		name         string
		versions     []int
		capabilities []string
		want         bool
	}{
		{name: "protected", versions: []int{1}, capabilities: []string{"worker-dpop", "sensitive-variables-v1"}, want: true},
		{name: "old worker", versions: []int{1}, capabilities: []string{"worker-dpop"}},
		{name: "missing proof", versions: []int{1}, capabilities: []string{"sensitive-variables-v1"}},
		{name: "unsupported protocol", versions: []int{2}, capabilities: []string{"worker-dpop", "sensitive-variables-v1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := supportsProtectedVariables(tt.versions, tt.capabilities); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
