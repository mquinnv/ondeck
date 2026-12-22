package main

import (
	"testing"
	"time"
)

func TestPrivilegedCommand(t *testing.T) {
	match := map[string]string{
		"npx prisma migrate deploy":                       "a database migration",
		"prisma migrate dev":                              "a database migration",
		"alembic upgrade head":                            "a database migration",
		"rails db:migrate":                                "a database migration",
		"helm upgrade --install web ./chart":              "a deploy",
		"kubectl rollout restart deploy/web":              "a deploy",
		"kubectl delete pod x":                            "a deploy",
		"kubectl apply -f k.yaml":                         "a deploy",
		"terraform apply":                                 "an infrastructure apply",
		"tofu apply":                                      "an infrastructure apply",
		"fly deploy":                                      "a deploy",
		"gh workflow run deploy.yml":                      "a deploy",
		"gh pr merge 1306 --squash":                       "a merge",
		"git push origin main":                            "a push to main",
		"git push origin HEAD:master":                     "a push to main",
		"git push -f origin main":                         "a push to main",
		"Bash command\n  git push origin main\n  Push it": "a push to main",
		// option tokens between the tool and its verb
		"kubectl -n beejax delete pod x":               "a deploy",
		"kubectl --context c apply -f x":               "a deploy",
		"kubectl --all-namespaces delete pod x":        "a deploy",
		"helm --kube-context prod upgrade web ./chart": "a deploy",
		"terraform -chdir=infra apply":                 "an infrastructure apply",
		"tofu -chdir infra destroy":                    "an infrastructure apply",
		"gh -R o/r pr merge 1306":                      "a merge",
		"gh pr --repo o/r merge 1306":                  "a merge",
		"git -C dir push origin main":                  "a push to main",
		"git -c user.name=x push origin master":        "a push to main",
		"git push origin +main":                        "a push to main",
		"git push origin HEAD:refs/heads/main":         "a push to main",
		"git push origin +HEAD:refs/heads/master":      "a push to main",
		"git push origin :main":                        "a push to main",
		"git push origin feature-x main":               "a push to main",
		// no refspec, or only HEAD/@: the branch it lands on is not shown
		"git push":              "a push that may go to main",
		"git push origin":       "a push that may go to main",
		"git push -u origin":    "a push that may go to main",
		"git push origin HEAD":  "a push that may go to main",
		"git push origin @":     "a push that may go to main",
		"git -C dir push":       "a push that may go to main",
		"git push --all origin": "a push that may go to main",
		"git push && echo done": "a push that may go to main",
	}
	for cmd, want := range match {
		got, ok := privilegedCommand(cmd)
		if !ok || got != want {
			t.Errorf("privilegedCommand(%q) = %q, %v; want %q", cmd, got, ok, want)
		}
	}
	for _, cmd := range []string{
		"kubectl get pods", "terraform plan", "git push origin feature-x",
		"git push -u origin worktree-voice-conductor", "git push origin main-fix",
		"git push origin feature/main", "gh pr view 1306",
		"psql $DATABASE_URL -c 'select 1'", `psql -c "ALTER TABLE x ADD y int"`,
		"go test ./...", "prisma generate",
		"git push -u origin feature-x", "git push origin HEAD:feature-x",
		"git push origin feature-x && echo main", "git -C dir push origin feature-x",
		"kubectl -n beejax get pods", "terraform -chdir=infra plan", "git status",
		"gh pr view 1306 --repo o/r", "git pushd",
	} {
		if got, ok := privilegedCommand(cmd); ok {
			t.Errorf("privilegedCommand(%q) matched (%q); want no match", cmd, got)
		}
	}
}

func TestPrivilegedCommandTruncated(t *testing.T) {
	got, ok := privilegedCommand("Bash command\n  kubectl get pods -n very-long-namespace --sel…\n  List")
	if !ok || got != "a truncated command" {
		t.Errorf("got %q, %v", got, ok)
	}
}

func TestVoiceDetail(t *testing.T) {
	opts := []remoteOption{
		{ID: "key:1", Label: "Yes"},
		{ID: "key:2", Label: "Yes, always", Broad: true},
		{ID: "key:3", Label: "No"},
	}
	for _, kind := range []string{"ask", "permit", "plan"} {
		d := remoteDetail{Kind: kind, Body: "b", Options: opts, Episode: "x"}
		got := voiceDetail(d, paneDialog{Kind: dialogAsk, Prompt: "git push origin main"}, detailSince)
		if got.Kind != kind {
			t.Errorf("%s: kind became %q", kind, got.Kind)
		}
		if len(got.Options) != 2 || got.Options[0].ID != "key:1" || got.Options[1].ID != "key:3" {
			t.Errorf("%s: broad not dropped: %+v", kind, got.Options)
		}
	}
	if len(opts) != 3 || !opts[1].Broad {
		t.Error("input options mutated")
	}

	d := remoteDetail{Kind: "permit", Body: "b", Options: opts, Episode: "x"}
	got := voiceDetail(d, paneDialog{Kind: dialogPermit, Prompt: "gh pr merge 1306 --squash"}, detailSince)
	if got.Kind != "desk" || got.Note != noteVoiceDesk+"a merge" || len(got.Options) != 0 || got.Options == nil {
		t.Errorf("privileged permit: %+v", got)
	}
	if got.Episode == "" || got.Episode == "x" {
		t.Errorf("episode not recomputed: %q", got.Episode)
	}

	safe := voiceDetail(d, paneDialog{Kind: dialogPermit, Prompt: "go test ./..."}, detailSince)
	if safe.Kind != "permit" || len(safe.Options) != 2 {
		t.Errorf("safe permit: %+v", safe)
	}
}

// A permit too long to show whole offers its Yes as broad, leaving voice only
// No: voice cannot approve it, so it goes to the desk.
func TestVoiceDetailOnlyNoIsDesk(t *testing.T) {
	d := remoteDetail{Kind: "permit", Body: "b", Episode: "x", Options: []remoteOption{
		{ID: "key:1", Label: "Yes", Broad: true},
		{ID: "key:2", Label: "Yes, always", Broad: true},
		{ID: "key:3", Label: "No"},
	}}
	got := voiceDetail(d, paneDialog{Kind: dialogPermit, Prompt: "go test ./..."}, detailSince)
	if got.Kind != "desk" || got.Note != noteVoiceDesk+"a long command" || len(got.Options) != 0 {
		t.Errorf("only No: %+v", got)
	}
	// An ask whose only narrow option is No stays an ask.
	d.Kind = "ask"
	if got := voiceDetail(d, paneDialog{Kind: dialogAsk}, detailSince); got.Kind != "ask" {
		t.Errorf("ask became %q", got.Kind)
	}
}

func TestVoiceDetailDeskEpisodeUsesSince(t *testing.T) {
	d := remoteDetail{Kind: "permit", Body: "b", Options: []remoteOption{{ID: "key:1", Label: "Yes"}}}
	dlg := paneDialog{Kind: dialogPermit, Prompt: "gh pr merge 1306 --squash"}
	a := voiceDetail(d, dlg, detailSince)
	b := voiceDetail(d, dlg, detailSince.Add(time.Second))
	if a.Episode == b.Episode {
		t.Error("different since gave the same desk episode")
	}
	if want := remoteEpisode(detailSince, "desk", "b", nil); a.Episode != want {
		t.Errorf("episode = %q, want %q", a.Episode, want)
	}
}
