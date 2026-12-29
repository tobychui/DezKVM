package automation

import (
	"net/http"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
)

var jobRoutes = []route{
	{"POST /copies", auth.Files, "Copy files", copyFiles},
	{"GET /jobs", auth.See, "", listJobs},
	{"GET /jobs/{id}", auth.See, "", showJob},
	{"DELETE /jobs/{id}", auth.See, "Stop a job", stopJob}, // the permission depends on the job
}

// started answers with a new job.
func (rq *request) started(job operate.Job, err error) error {
	if err != nil {
		return err
	}
	return rq.reply(http.StatusAccepted, job)
}

func copyFiles(rq *request) error {
	var in struct {
		From     string   `json:"from"`
		To       string   `json:"to"`
		Paths    []string `json:"paths"`
		Folder   string   `json:"folder"`
		Existing string   `json:"existing"`
		HandOver bool     `json:"hand_over"`
	}
	if err := rq.read(&in); err != nil {
		return err
	}
	if in.From == "" || in.To == "" {
		return bad("a copy needs the ports from and to")
	}
	if err := rq.Use(in.From); err != nil {
		return err
	}
	return rq.started(rq.CopyFiles(operate.Copy{To: in.To, Paths: in.Paths, Folder: in.Folder, Existing: in.Existing, HandOver: in.HandOver}))
}

func listJobs(rq *request) error {
	if err := rq.parameters(); err != nil {
		return err
	}
	return rq.reply(http.StatusOK, map[string]any{"jobs": rq.Jobs()})
}

func showJob(rq *request) error {
	wait := rq.seconds("seconds", 0)
	if err := rq.parameters(); err != nil {
		return err
	}
	job, err := rq.Job(rq.ctx, rq.r.PathValue("id"), wait)
	if err != nil {
		return err
	}
	return rq.reply(http.StatusOK, job)
}

func stopJob(rq *request) error {
	if err := rq.parameters(); err != nil {
		return err
	}
	return rq.done(rq.CancelJob(rq.ctx, rq.r.PathValue("id")))
}
