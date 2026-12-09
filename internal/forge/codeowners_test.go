package forge

import (
	"slices"
	"testing"
)

func TestCodeowners(t *testing.T) {
	c := ParseCodeowners(`# owners
*               @lead
*.md            @docs-writer docs@example.com
/internal/jobs/ @jobber @org/jobs-team
api/            @api-owner
/cmd/*.go       @cmdr
**/testdata     @tester
/vendor/
[Section]
broken[         @nobody
`)
	tests := []struct {
		path string
		want []string
	}{
		{"main.go", []string{"lead"}},
		{"README.md", []string{"docs-writer"}},
		{"internal/jobs/run.go", []string{"jobber"}},
		{"internal/jobs", []string{"jobber"}},
		{"./internal/jobs/sub/x.go", []string{"jobber"}},
		{"internal/api/routes.go", []string{"api-owner"}},
		{"api/v1.go", []string{"api-owner"}},
		{"cmd/main.go", []string{"cmdr"}},
		{"cmd/sub/main.go", []string{"lead"}},
		{"a/b/testdata/x.json", []string{"tester"}},
		{"vendor/lib/x.go", nil},
	}
	for _, tt := range tests {
		if got := c.UserOwners(tt.path); !slices.Equal(got, tt.want) {
			t.Errorf("UserOwners(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
	if got := ParseCodeowners("").UserOwners("x.go"); got != nil {
		t.Errorf("empty file owns %v", got)
	}
}
