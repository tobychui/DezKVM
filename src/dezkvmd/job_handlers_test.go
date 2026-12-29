package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
)

func TestVisibleJobs(t *testing.T) {
	testHost(t)
	start := func(kind jobs.Kind, ports ...string) {
		jobManager.Start(jobs.Options{Kind: kind, Ports: ports}, func(ctx context.Context, _ *jobs.Job) error {
			<-ctx.Done()
			return context.Cause(ctx)
		})
	}
	t.Cleanup(jobManager.Close)
	start(jobs.Image, "a")
	start(jobs.Copy, "a", "b")
	see := []auth.Permission{auth.See}
	for name, c := range map[string]struct {
		user *auth.User
		want int
	}{
		"admin":  {&auth.User{Role: auth.RoleAdmin}, 2},
		"a only": {&auth.User{Role: auth.RoleOperator, Ports: map[string][]auth.Permission{"a": see}}, 1},
		"both":   {&auth.User{Role: auth.RoleOperator, Ports: map[string][]auth.Permission{"a": see, "b": see}}, 2},
		"none":   {&auth.User{Role: auth.RoleOperator}, 0},
		"nobody": {nil, 0},
	} {
		if got := visibleJobs(c.user); len(got) != c.want {
			t.Errorf("%s sees %d jobs, want %d", name, len(got), c.want)
		}
	}
	if jobPermission(jobs.Image) != auth.Power || jobPermission(jobs.Move) != auth.Files {
		t.Error("wrong permission")
	}
}

func TestJobRequests(t *testing.T) {
	srv := testHost(t)
	j := jobManager.Start(jobs.Options{Kind: jobs.Copy, Title: "x", Ports: []string{"a", "b"}}, func(ctx context.Context, j *jobs.Job) error {
		j.Result("x")
		<-ctx.Done()
		return context.Cause(ctx)
	})
	t.Cleanup(jobManager.Close)
	path := "/api/v1/jobs/" + j.View().ID
	newBrowser(t, srv).want(http.StatusUnauthorized, "GET", path, "")

	b, _ := loggedIn(t, srv)
	var list []jobs.View
	if err := json.Unmarshal([]byte(b.want(http.StatusOK, "GET", "/api/v1/jobs", "")), &list); err != nil || len(list) != 1 || list[0].Title != "x" {
		t.Errorf("%+v, %v", list, err)
	}
	b.want(http.StatusOK, "GET", path, "")
	b.want(http.StatusNotFound, "GET", "/api/v1/jobs/unknown", "")
	b.want(http.StatusNoContent, "DELETE", path, "") // cancels
	_ = j.Wait()
	if v := j.View(); v.State != jobs.Cancelled {
		t.Errorf("%+v", v)
	}
	b.want(http.StatusNoContent, "DELETE", path, "") // takes it off the list
	if len(jobManager.List()) != 0 {
		t.Error("the job is still listed")
	}
	for _, path := range []string{"/api/v1/transfers", "/api/v1/transfers/check"} {
		b.want(http.StatusConflict, "POST", path, `{"from":"x","paths":["a"],"to":"y"}`)
	}
}
