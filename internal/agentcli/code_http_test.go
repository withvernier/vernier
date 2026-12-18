package agentcli

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestCodeHTTPBase(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	run("init", "-q")
	writeRepoFiles(t, dir, map[string]string{
		"src/app.ts":     `fastify.get("/same",same);fastify.get("/before",x);fastify.get("/changed",a)`,
		".gitattributes": "src/app.ts export-ignore\n",
		"routes.json":    `[{"method":"GET","path":"/same"},{"method":"GET","path":"/changed"}]`,
	})
	run("add", "src/app.ts", "routes.json", ".gitattributes")
	run("commit", "-qm", "test")
	writeRepoFiles(t, dir, map[string]string{
		"src/app.ts":  "\n" + `fastify.get("/same",same);fastify.get("/after",x);fastify.get("/changed",b)`,
		"routes.json": `[{"method":"GET","path":"/changed"},{"method":"GET","path":"/same"}]`,
	})
	for _, root := range []string{dir, dir + "/src"} {
		args := []string{"http", "-dir", root, "-base", "HEAD"}
		if root == dir {
			args = append(args, "-snapshot", "routes.json")
		}
		result := runCodeCLI(t, args...)
		got, _ := json.Marshal(result["changes"])
		if strings.TrimSpace(string(got)) != `{"added":["GET /after"],"changed":["GET /changed"],"removed":["GET /before"]}` {
			t.Fatal(root, string(got))
		}
	}
}
