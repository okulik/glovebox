package hostconfig

import (
	"slices"
	"testing"
)

// Squid refuses to load an allowlist where a wildcard follows an entry it
// already covers, so these cases mirror what `squid -k parse` accepts.
func TestAddDomain(t *testing.T) {
	cases := []struct {
		name          string
		content       string
		domain        string
		want          string
		wantCoveredBy string
		wantReplaced  []string
	}{
		{
			name:    "new domain is appended",
			content: "# head\n.anthropic.com\n", domain: "example.com",
			want: "# head\n.anthropic.com\nexample.com\n",
		},
		{
			name:    "missing trailing newline does not glue entries together",
			content: "go.dev", domain: "example.com",
			want: "go.dev\nexample.com\n",
		},
		{
			name:    "exact duplicate",
			content: "example.com\n", domain: "example.com",
			want: "example.com\n", wantCoveredBy: "example.com",
		},
		{
			name:    "host under an existing wildcard",
			content: ".example.com\n", domain: "api.example.com",
			want: ".example.com\n", wantCoveredBy: ".example.com",
		},
		{
			name:    "bare domain of an existing wildcard",
			content: ".example.com\n", domain: "example.com",
			want: ".example.com\n", wantCoveredBy: ".example.com",
		},
		{
			name:    "narrower wildcard under an existing wildcard",
			content: ".example.com\n", domain: ".api.example.com",
			want: ".example.com\n", wantCoveredBy: ".example.com",
		},
		{
			name:    "wildcard replaces every entry it covers",
			content: "# keep\nexample.com\ngo.dev\napi.example.com\n.cdn.example.com\n", domain: ".example.com",
			want:         "# keep\ngo.dev\n.example.com\n",
			wantReplaced: []string{"example.com", "api.example.com", ".cdn.example.com"},
		},
		{
			name:    "bare host does not cover its subdomains",
			content: "example.com\n", domain: "api.example.com",
			want: "example.com\napi.example.com\n",
		},
		{
			name:    "shared suffix without a label boundary is unrelated",
			content: "notexample.com\n", domain: ".example.com",
			want: "notexample.com\n.example.com\n",
		},
		{
			name:    "comparison ignores case",
			content: "Example.com\n", domain: ".EXAMPLE.com",
			want: ".example.com\n", wantReplaced: []string{"Example.com"},
		},
		{
			name:    "commented-out entry is not an entry",
			content: "# example.com\n", domain: "example.com",
			want: "# example.com\nexample.com\n",
		},
		{
			name:    "trailing comment is not part of the entry",
			content: "example.com # docs\n", domain: ".example.com",
			want: ".example.com\n", wantReplaced: []string{"example.com"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, coveredBy, replaced := AddDomain(tc.content, tc.domain)
			if got != tc.want {
				t.Errorf("content = %q, want %q", got, tc.want)
			}
			if coveredBy != tc.wantCoveredBy {
				t.Errorf("coveredBy = %q, want %q", coveredBy, tc.wantCoveredBy)
			}
			if !slices.Equal(replaced, tc.wantReplaced) {
				t.Errorf("replaced = %q, want %q", replaced, tc.wantReplaced)
			}
		})
	}
}
