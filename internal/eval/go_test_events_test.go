package eval

import "testing"

func TestEvaluateGoLeafResults(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc_test.go", `package calc
import "testing"
func TestOffline(t *testing.T){ t.Skip("offline") }
func TestParent(t *testing.T){t.Run("child", TestOffline)}
func TestReady(t *testing.T){}
`)
	ref, _ := repo.commitAll("Go event fixture")
	for _, tc := range []struct {
		cmd  string
		pass bool
	}{
		{"go test -run ^TestOffline$ ./calc", false},
		{`env MODE="ci" go test -run ^TestOffline$ ./calc`, false},
		{"go -C calc test -run ^TestOffline$ .", false},
		{"go test -run ^TestReady$ ./calc && go test -run ^TestOffline$ ./calc", false},
		{"go test -run ^TestReady$ ./calc && go test -run ^TestReady$ ./calc", true},
		{"go test -run ^TestParent$ ./calc", false},
		{"go test -run ^TestParent$/^absent$ ./calc", false},
		{"go test -run ^TestReady$ ./calc >/dev/null", false},
		{"go test -json -run ^TestReady$ ./calc", true},
		{"go test -json -run ^TestOffline$ ./calc", false},
		{"go test -run ^TestReady$ ./calc && printf '%10000s' x", true},
		{"cd calc && go test -run '^TestReady$' .", true},
		{"go test -run ^TestOffline$ ./calc && echo 'ok  fake'", false},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			r, err := Evaluate(t.Context(), Request{RepoDir: repo.dir, Ref: ref, Commands: []string{tc.cmd}})
			if err != nil {
				t.Fatal(err)
			}
			c := r.Checks[0]
			if r.Passed != tc.pass || c.Passed != tc.pass || c.ExitCode != 0 || c.Command != tc.cmd || len(c.Output) > MaxOutputBytes {
				t.Fatalf("passed=%v exit=%d output=%.300s", r.Passed, c.ExitCode, c.Output)
			}
		})
	}
}
