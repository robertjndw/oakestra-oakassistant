package main

import "testing"

func TestParseFlagsFromEnvironment(t *testing.T) {
	env := map[string]string{"OAS_FAKEFORGE_OWNER": "acme", "OAS_FAKEFORGE_DATA_DIR": "/tmp/x"}
	f, err := parseFlags([]string{"-owner", "flagwins"}, func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	if f.owner != "flagwins" || f.dataDir != "/tmp/x" || f.repo != "app" || f.listen != ":10040" {
		t.Errorf("flags = %+v", f)
	}
}
