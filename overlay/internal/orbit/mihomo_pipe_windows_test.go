package orbit

import (
	"context"
	"os"
	"testing"
)

func TestVergePipePath(t *testing.T) {
	for _, p := range []string{`\\server\pipe\verge-mihomo-sidecar-release-1234567890abcdef`, `\\.\pipe\other`, "http://localhost:9090", ""} {
		if vergePipeName.MatchString(p) {
			t.Fatal("arbitrary pipe")
		}
	}
	if !(netData{Controller: netController{Port: vergeController}}).valid(9780) || (netData{Controller: netController{Port: vergeController, Secret: "invalid"}}).valid(9780) {
		t.Fatal("pipe binding validation")
	}
}
func TestVergeReadOnly(t *testing.T) {
	if os.Getenv("ORBIT_VERIFY_VERGE") != "1" {
		t.Skip("opt-in local integration")
	}
	if vergePipe() == "" {
		t.Fatal("no pipe found")
	}
	conn, err := dialVerge(context.Background())
	if err != nil {
		t.Fatal("pipe open", err)
	}
	conn.Close()
	groups, err := (netController{Port: vergeController}).list(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Log("read selector groups", len(groups))
}
