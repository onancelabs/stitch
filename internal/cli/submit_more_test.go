package cli

import (
	"strings"
	"testing"

	"github.com/onancelabs/stitch/internal/forge"
	"github.com/onancelabs/stitch/internal/stack"
)

func TestSubmitRefusesWhenAParentMerged(t *testing.T) {
	fk := withFakeGitHub(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	writeFile(t, "f2.txt", "2\n")
	runSt(t, "create", "-a", "-m", "c2", "b2")
	runSt(t, "submit", "--no-open")
	fk.states[101] = "merged"
	calls := len(fk.ensures)

	err := execStitch("submit", "--no-open")

	if err == nil || !strings.Contains(err.Error(), "#101 (b1) already merged") || !strings.Contains(err.Error(), "st sync") {
		t.Fatalf("submit should point at st sync when a parent merged, got %v", err)
	}
	if len(fk.ensures) != calls {
		t.Error("submit must not touch any PR when a parent merged")
	}
}

func TestSubmitRefusesToRewindRemoteCommitsItNeverSaw(t *testing.T) {
	withFakeGitHub(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	runSt(t, "submit", "--no-open")

	// Someone else adds a commit to b1 on the remote.
	mustGit(t, "checkout", "-q", "-b", "other", "b1")
	writeFile(t, "theirs.txt", "theirs\n")
	mustGit(t, "add", "-A")
	mustGit(t, "commit", "-qm", "their commit")
	mustGit(t, "push", "-q", "origin", "other:b1")
	mustGit(t, "checkout", "-q", "b1")

	if err := execStitch("submit", "--no-open"); err == nil {
		t.Fatal("submit should refuse to overwrite a remote commit b1 never had")
	}
	if mustGit(t, "rev-parse", "origin/b1") != mustGit(t, "rev-parse", "other") {
		t.Error("the remote commit must survive")
	}
}

func TestSubmitPushIsAllOrNothing(t *testing.T) {
	withFakeGitHub(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	writeFile(t, "f2.txt", "2\n")
	runSt(t, "create", "-a", "-m", "c2", "b2")
	runSt(t, "submit", "--no-open")

	mustGit(t, "checkout", "-q", "-b", "other", "b2")
	writeFile(t, "theirs.txt", "theirs\n")
	mustGit(t, "add", "-A")
	mustGit(t, "commit", "-qm", "their commit")
	mustGit(t, "push", "-q", "origin", "other:b2")

	mustGit(t, "checkout", "-q", "b1")
	writeFile(t, "f1b.txt", "more\n")
	mustGit(t, "add", "-A")
	mustGit(t, "commit", "-qm", "c1 follow-up")
	runSt(t, "restack")
	before := remoteHeads(t)

	if err := execStitch("submit", "--no-open"); err == nil {
		t.Fatal("submit should fail when b2's remote has a commit the local b2 lacks")
	}
	if after := remoteHeads(t); after != before {
		t.Errorf("no branch on origin should move when one is rejected\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func remoteHeads(t *testing.T) string {
	t.Helper()
	return mustGit(t, "ls-remote", "--heads", "origin")
}

func TestTokenAuthEnvKeepsExistingGitConfigEnv(t *testing.T) {
	t.Setenv("GIT_CONFIG_COUNT", "2")
	env := tokenAuthEnv("tok")
	if env[0] != "GIT_CONFIG_COUNT=3" || !strings.HasPrefix(env[1], "GIT_CONFIG_KEY_2=http.https://github.com/.extraheader") || !strings.HasPrefix(env[2], "GIT_CONFIG_VALUE_2=AUTHORIZATION: basic ") {
		t.Errorf("the token entry should go at index 2, got %v", env)
	}

	for _, count := range []string{"", "nonsense", "-1"} {
		t.Setenv("GIT_CONFIG_COUNT", count)
		env := tokenAuthEnv("tok")
		if env[0] != "GIT_CONFIG_COUNT=1" || !strings.HasPrefix(env[1], "GIT_CONFIG_KEY_0=") || !strings.HasPrefix(env[2], "GIT_CONFIG_VALUE_0=") {
			t.Errorf("GIT_CONFIG_COUNT=%q should start the token entry at index 0, got %v", count, env)
		}
	}
}

func TestSubmitWontRetargetAPRItDidNotOpen(t *testing.T) {
	fk := withFakeGitHub(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	fk.byHead["b1"], fk.bases[50] = 50, "next"

	err := execStitch("submit", "--no-open")
	if err == nil || !strings.Contains(err.Error(), "--retarget") {
		t.Fatalf("submit should refuse to move PR #50 off next, got %v", err)
	}
	if len(fk.edits) != 0 || len(fk.ensures) != 0 {
		t.Errorf("no PR should be touched: %+v %+v", fk.edits, fk.ensures)
	}
	if heads := mustGit(t, "ls-remote", "--heads", "origin"); heads != "" {
		t.Errorf("nothing should be pushed before the refusal, got:\n%s", heads)
	}

	runSt(t, "submit", "--no-open", "--retarget")
	if fk.bases[50] != "main" {
		t.Errorf("--retarget should move PR #50 onto main, got %q", fk.bases[50])
	}
}

func TestSubmitRetargetsItsOwnPR(t *testing.T) {
	fk := withFakeGitHub(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	runSt(t, "submit", "--no-open")
	fk.bases[101] = "gone-parent"

	runSt(t, "submit", "--no-open")

	if fk.bases[101] != "main" {
		t.Errorf("a PR stitch opened should follow the stack's base, got %q", fk.bases[101])
	}
}

func TestSubmitTitleTemplateAndReadyDefault(t *testing.T) {
	fk := withFakeGitHub(t)
	mustGit(t, "config", "stitch.prTitle", "[{type}] {subject}")
	mustGit(t, "config", "stitch.submitReady", "true")
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "feat(api): give the model its tools", "b1")
	writeFile(t, "f2.txt", "2\n")
	runSt(t, "create", "-a", "-m", "Plain subject", "b2")

	runSt(t, "submit", "--no-open")

	if got := fk.ensures[0].title; got != "[feat] give the model its tools" {
		t.Errorf("conventional subject should be templated, got %q", got)
	}
	if got := fk.ensures[1].title; got != "Plain subject" {
		t.Errorf("other subjects pass through, got %q", got)
	}
	if fk.ensures[0].draft {
		t.Error("stitch.submitReady should open PRs for review")
	}

	runSt(t, "submit", "--no-open", "--draft")
	if !fk.ensures[len(fk.ensures)-1].draft {
		t.Error("--draft should override stitch.submitReady")
	}
}

func TestDescribeIsUsedOnCreateAndAppliedOnceToExistingPR(t *testing.T) {
	fk := withFakeGitHub(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	writeFile(t, "f2.txt", "2\n")
	runSt(t, "create", "-a", "-m", "c2", "b2")

	runSt(t, "describe", "b1", "--title", "[feat] first")
	runSt(t, "submit", "--no-open")
	if fk.ensures[0].title != "[feat] first" {
		t.Errorf("a new PR should take the described title, got %q", fk.ensures[0].title)
	}

	writeFile(t, "body.md", "Written by hand.\n")
	runSt(t, "describe", "--title", "[feat] second", "--body-file", "body.md")
	mustGit(t, "clean", "-fq")
	runSt(t, "submit", "--no-open")
	want := editCall{102, forge.PREdit{Title: "[feat] second", Body: "Written by hand."}}
	if len(fk.edits) != 1 || fk.edits[0] != want {
		t.Fatalf("the description should be applied to the existing PR: %+v", fk.edits)
	}
	if m, _ := stack.ReadMeta("b2"); m.Title != "" || m.Body != "" {
		t.Error("an applied description should be cleared")
	}

	runSt(t, "submit", "--no-open")
	if len(fk.edits) != 1 {
		t.Errorf("a description is applied once, then left alone: %+v", fk.edits)
	}
}
