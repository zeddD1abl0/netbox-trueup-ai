//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// testCLIEnv, when set, holds the arguments, as a JSON array, that the test
// binary runs as the command, instead of the tests: a test runs the command
// as a process of its own, to kill it.
const testCLIEnv = "NETBOX_TRUEUP_AI_TEST_CLI"

// runTestCLI runs the command with the arguments raw holds, as main does,
// and returns its exit code.
func runTestCLI(raw string) int {
	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		fmt.Fprintln(os.Stderr, "read the arguments:", err)
		return exitFailure
	}
	a := &app{
		stdout: os.Stdout, stderr: os.Stderr, environ: os.Environ(),
		defaultConfigFile: filepath.Join(os.TempDir(), "netbox-trueup-ai-test-absent-"+strconv.Itoa(os.Getpid())+".yaml"),
	}
	return run(context.Background(), a, args)
}

// seeded is what seedCode1 made in NetBox: the target's Co, its CODE-1 at
// 2U, its RP1 with 2 positions, and its FP1 mapped to RP1's position 2,
// where the target's file has 1U, 1 position and position 1.
type seeded struct {
	maker, deviceType, rear, front int64
}

func seedCode1(t *testing.T, target planTarget) seeded {
	t.Helper()
	ctx := t.Context()
	var s seeded
	var mfr, dt, rear, front struct{ ID int64 }
	if err := nb.Post(ctx, "/api/dcim/manufacturers/", map[string]any{"name": target.prefix + " Co", "slug": target.slug() + "-co"}, &mfr); err != nil {
		t.Fatal(err)
	}
	if err := nb.Post(ctx, "/api/dcim/device-types/", map[string]any{
		"manufacturer": mfr.ID, "model": target.code + "-1", "slug": target.slug() + "-co-1", "u_height": 2, "is_full_depth": false,
	}, &dt); err != nil {
		t.Fatal(err)
	}
	if err := nb.Post(ctx, "/api/dcim/rear-port-templates/", map[string]any{
		"device_type": dt.ID, "name": "RP1", "type": "8p8c", "positions": 2,
	}, &rear); err != nil {
		t.Fatal(err)
	}
	if err := nb.Post(ctx, "/api/dcim/front-port-templates/", map[string]any{
		"device_type": dt.ID, "name": "FP1", "type": "8p8c", "positions": 1,
		"rear_ports": []any{map[string]any{"position": 1, "rear_port": rear.ID, "rear_port_position": 2}},
	}, &front); err != nil {
		t.Fatal(err)
	}
	s.maker, s.deviceType, s.rear, s.front = mfr.ID, dt.ID, rear.ID, front.ID
	return s
}

// commitFiles commits files to the repository in dir, as a new version.
func commitFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	repo, err := gogit.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = repo.Close() }()
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := wt.Add(name); err != nil {
			t.Fatal(err)
		}
	}
	sig := &object.Signature{Name: "Test", Email: "test@example.com", When: time.Unix(1700000100, 0)}
	if _, err := wt.Commit("change device types\n", &gogit.CommitOptions{Author: sig, Committer: sig}); err != nil {
		t.Fatal(err)
	}
}

// uHeight reads a device type's height from NetBox's main.
func uHeight(t *testing.T, id int64) float64 {
	t.Helper()
	var dt struct {
		UHeight float64 `json:"u_height"`
	}
	if err := nb.Get(t.Context(), "/api/dcim/device-types/"+strconv.FormatInt(id, 10)+"/", nil, &dt); err != nil {
		t.Fatal(err)
	}
	return dt.UHeight
}

// TestApplyStaleInNetBox applies plans that no longer hold: an object edited
// in NetBox since the plan read it, which NetBox refuses with 412; a front
// port's mappings changed from its rear port's side, which leaves the front
// port's ETag as it was, and which a read of the front port finds; and a
// file of the plan changed in its source, which stops the apply before
// anything is written. After each stop, a new plan applies, and compare
// finds the device type in step.
func TestApplyStaleInNetBox(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		target planTarget
		// change changes NetBox or the source once the plan is built.
		change func(t *testing.T, s seeded, dir string, files map[string]string, env []string, configure func(*app))
		// code is apply's exit code, and stale the operation it stops at
		// as stale, or "" if it writes nothing.
		code  int
		stale string
	}{
		{
			name: "edited", target: planTarget{prefix: "Stale Edit", code: "SE"},
			change: func(t *testing.T, s seeded, _ string, _ map[string]string, _ []string, _ func(*app)) {
				if err := nb.Patch(t.Context(), "/api/dcim/device-types/"+strconv.FormatInt(s.deviceType, 10)+"/", map[string]any{"description": "edited"}, nil); err != nil {
					t.Fatal(err)
				}
			},
			code: exitApplyStopped, stale: "update dcim.devicetype",
		},
		{
			name: "mapped from the rear port", target: planTarget{prefix: "Stale Map", code: "SM"},
			change: func(t *testing.T, s seeded, _ string, _ map[string]string, _ []string, _ func(*app)) {
				// NetBox refuses a set holding a front port position
				// already mapped, so the mapping is cleared first.
				rear := "/api/dcim/rear-port-templates/" + strconv.FormatInt(s.rear, 10) + "/"
				for _, mappings := range [][]any{{}, {map[string]any{"position": 1, "front_port": s.front, "front_port_position": 1}}} {
					if err := nb.Patch(t.Context(), rear, map[string]any{"front_ports": mappings}, nil); err != nil {
						t.Fatal(err)
					}
				}
			},
			code: exitApplyStopped, stale: "update dcim.frontporttemplate",
		},
		{
			name: "file changed", target: planTarget{prefix: "Stale File", code: "SF"},
			change: func(t *testing.T, _ seeded, dir string, files map[string]string, env []string, configure func(*app)) {
				name := "device-types/Stale File Co/SF-1.yaml"
				commitFiles(t, dir, map[string]string{name: strings.Replace(files[name], "u_height: 1\n", "u_height: 3\n", 1)})
				if r := runCLIApp(t, nil, configure, env, "source", "fetch"); r.code != exitOK {
					t.Fatalf("source fetch: exit code %d\nstderr: %s", r.code, r.stderr)
				}
			},
			code: exitApplyNothing,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			files := c.target.files()
			repo, pool, _, dir := gitRepoIn(t, libraryFiles(t, files))
			env := parityEnv(t, repo, false)
			configure := trust(pool)
			fetched(t, pool, env)
			s := seedCode1(t, c.target)
			runLinks(t, configure, env, exitOK, "import", "--model", c.target.code+"-1")
			runPlanJSON(t, configure, env, exitOK, "plan")
			c.change(t, s, dir, files, env, configure)

			if c.stale == "" {
				r := runCLIApp(t, nil, configure, env, "apply", "1")
				if want := "file device-types/" + c.target.prefix + " Co/" + c.target.code + "-1.yaml of source lib has changed"; r.code != c.code || r.stdout != "" || !strings.Contains(r.stderr, want) {
					t.Errorf("apply 1: exit code %d, stdout %q\nstderr: %s\nwant it to hold %q", r.code, r.stdout, r.stderr, want)
				}
				if h := uHeight(t, s.deviceType); h != 2 {
					t.Errorf("NetBox's %s-1 is %gU, want 2", c.target.code, h)
				}
				if shown := runPlanJSON(t, configure, env, exitOK, "run", "show"); shown.Plan.State != store.PlanReady {
					t.Errorf("plan 1 is %s", shown.Plan.State)
				}
			} else {
				out := runApplyJSON(t, configure, env, c.code, "apply", "1")
				i := slices.IndexFunc(out.Operations, func(op applyOperationJSON) bool { return op.Result != nil && *op.Result == store.OpStale })
				if out.Plan.State != store.PlanStale || out.Stopped == nil || out.Stopped.Reason != store.StopStale || i < 0 ||
					!strings.HasPrefix(opResults(out.Operations)[i], strconv.FormatInt(out.Operations[i].Seq, 10)+" "+c.stale) {
					t.Errorf("apply = %+v\n%q", out.Stopped, opResults(out.Operations))
				}
			}

			// Planned again, it applies.
			again := runPlanJSON(t, configure, env, exitOK, "plan")
			runApplyJSON(t, configure, env, exitOK, "apply", strconv.FormatInt(*again.Plan.ID, 10))
			got, code := compareJSONRun(t, env, configure, "--model", c.target.code+"-1")
			// The manufacturer, which wasn't imported, is a candidate.
			want := []string{"candidate " + c.target.prefix + " Co: in step", "linked " + c.target.code + "-1: in step"}
			if diff := cmp.Diff(want, linkedNotInStep(got)); diff != "" || code != exitOK {
				t.Errorf("compare exits with %d, and finds (-want +got):\n%s", code, diff)
			}
		})
	}
}

// hangingProxy passes requests to NetBox, but its hangAt'th write, which it
// passes on and then never answers, as a connection lost after NetBox made
// the write would.
type hangingProxy struct {
	srv    *httptest.Server
	mu     sync.Mutex
	writes int
	hangAt int
	hung   chan struct{}
}

func newHangingProxy(t *testing.T, target string, hangAt int) *hangingProxy {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	p := &hangingProxy{hangAt: hangAt, hung: make(chan struct{})}
	rp := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) { pr.SetURL(u) }}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		write := r.Method == http.MethodPost || r.Method == http.MethodPatch
		p.mu.Lock()
		if write {
			p.writes++
		}
		hang := write && p.writes == p.hangAt
		p.mu.Unlock()
		if !hang {
			rp.ServeHTTP(w, r)
			return
		}
		out := r.Clone(r.Context())
		out.RequestURI, out.URL.Scheme, out.URL.Host, out.Host = "", u.Scheme, u.Host, u.Host
		resp, err := http.DefaultTransport.RoundTrip(out)
		if err != nil {
			t.Errorf("pass on %s %s: %v", r.Method, r.URL.Path, err)
		} else {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		close(p.hung)
		<-r.Context().Done()
	}))
	t.Cleanup(p.srv.Close)
	return p
}

// TestApplyRecoversInNetBox kills an apply, running as a process of its own,
// once NetBox has made a write whose answer never reached it, through a
// proxy that hangs; apply --recover then finds, by reading NetBox, that the
// write was made, and links it; and the plan after it completes the
// device type.
func TestApplyRecoversInNetBox(t *testing.T) {
	t.Parallel()
	target := planTarget{prefix: "Recover", code: "RC"}
	repo, pool, _ := libraryRepo(t, target.files())
	proxy := newHangingProxy(t, nb.URL, 2)
	env := withEnv(parityEnv(t, repo, false), "TRUEUP_NETBOX_URL", proxy.srv.URL)
	configure := trust(pool)
	fetched(t, pool, env)
	runLinks(t, configure, env, exitOK, "import", "--model", target.code+"-3")
	out := runPlanJSON(t, configure, env, exitOK, "plan")
	if ops := planOps(out.Plan); len(ops) < 3 || !strings.HasPrefix(ops[1], "2 create dcim.devicetype ") {
		t.Fatalf("operations = %q", ops)
	}

	// The apply, as a process, hangs at its second write, the device type,
	// which NetBox makes; then it is killed.
	args, err := json.Marshal([]string{"apply", strconv.FormatInt(*out.Plan.ID, 10)})
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self, "-test.run=^$") //nolint:gosec // the test binary itself, run as the command (runTestCLI)
	cmd.Env = append(slices.Clone(env), "PATH="+os.Getenv("PATH"), "HOME="+os.Getenv("HOME"), testCLIEnv+"="+string(args))
	var output strings.Builder
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-proxy.hung:
	case err := <-done:
		t.Fatalf("apply ended before its second write: %v\n%s", err, output.String())
	case <-time.After(3 * time.Minute):
		t.Fatalf("apply didn't send its second write\n%s", output.String())
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatalf("the apply killed ended well\n%s", output.String())
	}

	// PostgreSQL releases the apply lock once it sees the connection gone.
	var recovered applyResult
	for deadline := time.Now().Add(time.Minute); ; {
		r := runCLIApp(t, nil, configure, env, "apply", "--recover", "-o", "json")
		if r.code == exitApplyNothing && strings.Contains(r.stderr, "another apply of this NetBox is running") && time.Now().Before(deadline) {
			time.Sleep(time.Second)
			continue
		}
		if r.code != exitOK {
			t.Fatalf("apply --recover: exit code %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
		}
		if err := json.Unmarshal([]byte(r.stdout), &recovered); err != nil {
			t.Fatal(err)
		}
		break
	}
	if len(recovered.Recovered) != 1 || recovered.Recovered[0].Plan.State != store.PlanFailed || recovered.Recovered[0].Stopped == nil ||
		recovered.Recovered[0].Stopped.Reason != store.StopInterrupted {
		t.Fatalf("apply --recover = %+v", recovered)
	}
	ops := recovered.Recovered[0].Operations
	if len(ops) != 1 || ops[0].Seq != 2 || ops[0].Result == nil || *ops[0].Result != store.OpSucceeded || ops[0].NetBoxID == nil {
		t.Fatalf("recovered %q", opResults(ops))
	}
	// NetBox has the device type once, and it is linked.
	var page struct {
		Count   int `json:"count"`
		Results []struct {
			ID int64 `json:"id"`
		} `json:"results"`
	}
	if err := nb.Get(t.Context(), "/api/dcim/device-types/", url.Values{"model": {target.code + "-3"}}, &page); err != nil || page.Count != 1 || page.Results[0].ID != *ops[0].NetBoxID {
		t.Errorf("NetBox has %+v (%v), want #%d alone", page, err, *ops[0].NetBoxID)
	}
	if r := runCLIApp(t, nil, configure, env, "links"); r.code != exitOK || !strings.Contains(r.stdout, "#"+strconv.FormatInt(*ops[0].NetBoxID, 10)) {
		t.Errorf("links: exit code %d, printed\n%s", r.code, r.stdout)
	}

	// The next plan completes it.
	again := runPlanJSON(t, configure, env, exitOK, "plan")
	runApplyJSON(t, configure, env, exitOK, "apply", strconv.FormatInt(*again.Plan.ID, 10))
	got, code := compareJSONRun(t, env, configure, "--manufacturer", target.prefix+" New")
	if diff := cmp.Diff([]string{"linked " + target.prefix + " New: in step", "linked " + target.code + "-3: in step"}, linkedNotInStep(got)); diff != "" || code != exitOK {
		t.Errorf("compare exits with %d, and finds (-want +got):\n%s", code, diff)
	}
}
