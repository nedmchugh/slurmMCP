// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// Options configures a Client.
type Options struct {
	// Executor runs commands. Required.
	Executor Executor
	// Binaries records which commands exist. Required.
	Binaries *Binaries
	// Logger receives debug logs for every command and info logs for every
	// action. Nil discards logs.
	Logger *slog.Logger
	// ParseMode is "auto" (or empty), "json" or "text".
	ParseMode string
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
	// Location is the time zone of text-mode timestamps; nil means
	// time.Local (Slurm prints local time).
	Location *time.Location
	// Stat checks script paths; nil means os.Stat.
	Stat func(string) (fs.FileInfo, error)
}

// Client runs Slurm operations: it builds commands, runs them through the
// Executor, maps failures to *Error, and parses output into typed values.
// It is safe for concurrent use.
type Client struct {
	exec       Executor
	bins       *Binaries
	logger     *slog.Logger
	now        func() time.Time
	loc        *time.Location
	stat       func(string) (fs.FileInfo, error)
	forcedMode string

	mu         sync.Mutex
	detected   bool
	version    *Version
	mode       string
	modeReason string
	// textOnly records commands found to lack --json support (for example
	// scontrol in Slurm 21.08, whose squeue, sinfo and sacct do have it),
	// mapped to the error that revealed it. They use text mode from then
	// on while other commands stay in JSON mode.
	textOnly map[string]string
}

// New returns a Client. Call Detect once before use to choose the parsing
// mode from the Slurm version; until then JSON is tried first.
func New(opts Options) *Client {
	c := &Client{
		exec:     opts.Executor,
		bins:     opts.Binaries,
		logger:   opts.Logger,
		now:      opts.Now,
		loc:      opts.Location,
		stat:     opts.Stat,
		mode:     ModeJSON,
		textOnly: map[string]string{},
	}
	if c.logger == nil {
		c.logger = slog.New(slog.DiscardHandler)
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.loc == nil {
		c.loc = time.Local
	}
	if c.stat == nil {
		c.stat = os.Stat
	}
	switch opts.ParseMode {
	case ModeJSON, ModeText:
		c.forcedMode = opts.ParseMode
		c.mode = opts.ParseMode
		c.modeReason = "set by configuration"
	default:
		c.modeReason = "Slurm version not yet detected; trying JSON first"
	}
	return c
}

// minJSONVersion is the first release whose JSON output auto mode uses.
//
// --json exists from 21.08, but releases before 23.02 render it with the
// old OpenAPI plugins (v0.0.37/v0.0.38), which lose information the text
// output has: recorded output from 21.08 and 22.05 (testdata/) shows sacct
// with no user and a 0:0 exit code for a job that exited with 3, squeue
// with null time limits and finished jobs in the default listing, and
// scontrol without --json at all. 23.02 introduced the data_parser plugins
// (v0.0.39 onwards), whose output is complete in the 23.11 and 24.11
// recordings. --parse-mode=json still forces JSON on older releases.
var minJSONVersion = Version{Major: 23, Minor: 2, Raw: "23.02"}

// Detect runs `sinfo --version` (or `scontrol --version` if sinfo is
// missing), records the version and chooses the parsing mode. Failure is
// not fatal: the version is reported as unknown and JSON is tried first.
func (c *Client) Detect(ctx context.Context) {
	v, err := c.detectVersion(ctx)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.detected = true
	if err == nil {
		c.version = &v
	}
	if c.forcedMode != "" {
		return
	}
	switch {
	case err != nil:
		c.mode = ModeJSON
		c.modeReason = "Slurm version unknown (" + err.Error() + "); trying JSON first, text if unsupported"
	case v.AtLeast(minJSONVersion.Major, minJSONVersion.Minor):
		c.mode = ModeJSON
		c.modeReason = fmt.Sprintf("Slurm %s supports --json", v)
	default:
		c.mode = ModeText
		c.modeReason = fmt.Sprintf("Slurm %s predates complete JSON output (data_parser, %s)", v, minJSONVersion)
	}
	c.logger.Info("slurm parsing mode selected", "version", c.versionString(), "mode", c.mode, "reason", c.modeReason)
}

func (c *Client) detectVersion(ctx context.Context) (Version, error) {
	cmd := versionCmd()
	if !c.bins.Has(cmd.Name) {
		cmd.Name = cmdScontrol
	}
	res, err := c.run(ctx, cmd, "report its version")
	if err != nil {
		return Version{}, err
	}
	return ParseVersion(res.Stdout)
}

// versionString must be called with c.mu held.
func (c *Client) versionString() string {
	if c.version == nil {
		return ""
	}
	return c.version.String()
}

// Mode returns the parsing mode in use and why it was chosen.
func (c *Client) Mode() (mode, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mode, c.modeReason
}

// TextFallbacks lists commands that use text mode because they lack --json
// support, each with the reason, while the overall mode is JSON.
func (c *Client) TextFallbacks() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.textOnly))
	for _, name := range CommandNames {
		if reason, ok := c.textOnly[name]; ok {
			out = append(out, name+": "+reason)
		}
	}
	return out
}

// modeFor returns the parsing mode to use for the JSON-mode command name.
func (c *Client) modeFor(jsonCommand string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.textOnly[jsonCommand]; ok && c.mode == ModeJSON {
		return ModeText
	}
	return c.mode
}

// markTextOnly records that a command lacks --json support.
func (c *Client) markTextOnly(command string, cause error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.textOnly[command]; ok {
		return
	}
	reason := "no --json support"
	var e *Error
	if errors.As(cause, &e) && e.Stderr != "" {
		reason += " (" + e.Stderr + ")"
	}
	c.textOnly[command] = reason
	c.logger.Warn("command lacks JSON output; using text mode for it", "command", command, "reason", reason)
}

// run executes cmd and turns a non-zero exit into an *Error. op describes
// the operation for error messages ("list jobs").
func (c *Client) run(ctx context.Context, cmd Command, op string) (Result, error) {
	if !c.bins.Has(cmd.Name) {
		return Result{}, c.bins.NotFoundError(cmd.Name)
	}
	start := time.Now()
	res, err := c.exec.Run(ctx, cmd)
	attrs := []any{"command", cmd.Name, "args", cmd.Args, "exit_code", res.ExitCode,
		"duration", time.Since(start).Round(time.Millisecond)}
	if err != nil {
		attrs = append(attrs, "error", err)
	}
	if res.ExitCode != 0 || err != nil {
		attrs = append(attrs, "stderr", stderrExcerpt(res.Stderr))
	}
	c.logger.Debug("slurm command", attrs...)
	if err != nil {
		return res, err
	}
	if res.ExitCode != 0 {
		return res, commandError(cmd.Name, cmd.Args, res, op)
	}
	// WORKAROUND: sacct before 23.02 exits 0 when it cannot reach slurmdbd:
	// it prints the errors on stderr and nothing on stdout, which would
	// otherwise read as "no jobs" (recorded in testdata/slurm-21.08 and
	// 22.05, err-sacct-dbd-down). Treat a successful sacct whose stderr says
	// the database is unreachable as the failure it is. Later releases exit
	// 1, which the check above handles.
	if cmd.Name == cmdSacct && len(res.Stderr) > 0 && classify(cmd.Name, string(res.Stderr)) == KindAccountingUnavailable {
		return res, commandError(cmd.Name, cmd.Args, res, op)
	}
	return res, nil
}

// query runs the command for the current mode and parses its output. In
// auto mode, a command that turns out to lack --json is retried in text
// mode and stays in text mode afterwards; a forced --parse-mode never
// falls back.
func (c *Client) query(ctx context.Context, op string, build func(mode string) Command, parse func(mode string, out []byte) error) error {
	mode := c.modeFor(build(ModeJSON).Name)
	cmd := build(mode)
	// In JSON mode node queries use scontrol, in text mode sinfo. If only
	// the text-mode command is installed, use it rather than fail.
	if mode == ModeJSON && c.forcedMode == "" && !c.bins.Has(cmd.Name) {
		if text := build(ModeText); text.Name != cmd.Name && c.bins.Has(text.Name) {
			mode, cmd = ModeText, text
		}
	}
	res, err := c.run(ctx, cmd, op)
	if err != nil && mode == ModeJSON && c.forcedMode == "" && IsKind(err, KindJSONUnsupported) {
		c.markTextOnly(cmd.Name, err)
		mode = ModeText
		cmd = build(mode)
		res, err = c.run(ctx, cmd, op)
	}
	if err != nil {
		return err
	}
	if perr := parse(mode, res.Stdout); perr != nil {
		if errors.Is(perr, errSlurmReported) {
			res.Stderr = []byte(perr.Error())
			return commandError(cmd.Name, cmd.Args, res, op)
		}
		return parseError(cmd.Name, cmd.Args, mode, res.Stdout, perr)
	}
	return nil
}

// ListNodes returns every node, optionally filtered.
func (c *Client) ListNodes(ctx context.Context, f NodeFilter) ([]Node, error) {
	if f.Partition != "" {
		if err := ValidatePartition(f.Partition); err != nil {
			return nil, err
		}
	}
	if f.State != "" {
		s, err := ValidateNodeStateFilter(f.State)
		if err != nil {
			return nil, err
		}
		f.State = s
	}
	var nodes []Node
	err := c.query(ctx, "list nodes",
		func(mode string) Command { return listNodesCmd(mode, f) },
		func(mode string, out []byte) (err error) {
			nodes, err = c.parseNodes(mode, out)
			return err
		})
	if err != nil {
		return nil, err
	}
	filtered := nodes[:0]
	for _, n := range nodes {
		if (f.Partition == "" || contains(n.Partitions, f.Partition)) && nodeMatchesState(n, f.State) {
			filtered = append(filtered, n)
		}
	}
	return filtered, nil
}

func (c *Client) parseNodes(mode string, out []byte) ([]Node, error) {
	if mode == ModeJSON {
		return ParseNodesJSON(out)
	}
	return ParseNodesText(out, c.loc)
}

// GetNode returns one node.
func (c *Client) GetNode(ctx context.Context, name string) (Node, error) {
	if err := ValidateNodeName(name); err != nil {
		return Node{}, err
	}
	var nodes []Node
	err := c.query(ctx, "show node "+name,
		func(mode string) Command { return getNodeCmd(mode, name) },
		func(mode string, out []byte) (err error) {
			nodes, err = c.parseNodes(mode, out)
			return err
		})
	if err != nil && !IsKind(err, KindNotFound) {
		return Node{}, err
	}
	for _, n := range nodes {
		if n.Name == name {
			return n, nil
		}
	}
	return Node{}, &Error{Kind: KindNotFound, ExitCode: -1, Msg: fmt.Sprintf("node %q not found", name)}
}

// ListJobs returns active jobs (squeue) and, if requested, jobs that
// finished recently (sacct). If sacct fails the active jobs are still
// returned, with a warning.
func (c *Client) ListJobs(ctx context.Context, f JobFilter) (JobList, error) {
	if err := validateJobFilter(&f); err != nil {
		return JobList{}, err
	}
	active, err := c.activeJobs(ctx, "list jobs", func(mode string) Command { return listJobsCmd(mode, f) })
	if err != nil {
		return JobList{}, err
	}
	if f.State == "" {
		// WORKAROUND: squeue lists only active jobs by default, but the
		// --json output of releases before 23.02 also includes jobs that
		// finished within MinJobAge (see testdata/slurm-21.08 and 22.05).
		// Drop them so every mode and release agrees; finished jobs come
		// from sacct when IncludeFinished is set. The cleaner alternative,
		// relying on squeue's own default filter, does not work there, and
		// auto mode avoids JSON on those releases anyway: this only matters
		// with --parse-mode=json.
		active = slices.DeleteFunc(active, func(j Job) bool { return !activeJobStates[j.State] })
	}
	list := JobList{Jobs: filterJobs(active, f)}
	if !f.IncludeFinished {
		return list, nil
	}
	since := f.Since
	if since <= 0 {
		since = DefaultFinishedWindow
	}
	finished, err := c.sacctJobs(ctx, "list finished jobs", func(mode string) Command {
		return sacctListCmd(mode, f, c.now().Add(-since).In(c.loc))
	})
	if err != nil {
		list.Warnings = append(list.Warnings, "finished jobs omitted: "+err.Error())
		return list, nil
	}
	seen := map[string]bool{}
	for _, j := range list.Jobs {
		seen[j.JobID] = true
	}
	for _, j := range filterJobs(finished, f) {
		if !activeJobStates[j.State] && !seen[j.JobID] {
			list.Jobs = append(list.Jobs, j)
		}
	}
	return list, nil
}

func validateJobFilter(f *JobFilter) error {
	if f.User != "" {
		if err := ValidateUser(f.User); err != nil {
			return err
		}
	}
	if f.Partition != "" {
		if err := ValidatePartition(f.Partition); err != nil {
			return err
		}
	}
	if f.State != "" {
		s, err := ValidateJobStateFilter(f.State)
		if err != nil {
			return err
		}
		f.State = s
	}
	if f.Since < 0 {
		return invalidInput("the finished-job window must be positive")
	}
	return nil
}

// filterJobs applies the filters locally as well as on the command line,
// so the result is the same whichever filter options a release's --json
// output honours.
func filterJobs(jobs []Job, f JobFilter) []Job {
	out := make([]Job, 0, len(jobs))
	for _, j := range jobs {
		if (f.User == "" || j.User == f.User) &&
			(f.Partition == "" || j.Partition == f.Partition || contains(strings.Split(j.Partition, ","), f.Partition)) &&
			(f.State == "" || j.State == f.State) {
			out = append(out, j)
		}
	}
	return out
}

func (c *Client) activeJobs(ctx context.Context, op string, build func(string) Command) ([]Job, error) {
	var jobs []Job
	err := c.query(ctx, op, build, func(mode string, out []byte) (err error) {
		if mode == ModeJSON {
			jobs, err = ParseJobsJSON(out, c.now())
		} else {
			jobs, err = ParseJobsText(out, c.loc)
		}
		return err
	})
	return jobs, err
}

func (c *Client) sacctJobs(ctx context.Context, op string, build func(string) Command) ([]Job, error) {
	var jobs []Job
	err := c.query(ctx, op, build, func(mode string, out []byte) (err error) {
		if mode == ModeJSON {
			jobs, err = ParseSacctJSON(out)
		} else {
			jobs, err = ParseSacctText(out, c.loc)
		}
		return err
	})
	return jobs, err
}

// GetJob returns the records for one job ID: usually one, or every task
// when id names a whole job array. It checks the active queue first and
// falls back to accounting (sacct) for finished jobs, or when the
// controller cannot be reached.
func (c *Client) GetJob(ctx context.Context, id string) (JobList, error) {
	if err := ValidateJobID(id); err != nil {
		return JobList{}, err
	}
	active, qerr := c.activeJobs(ctx, "show job "+id, func(mode string) Command { return getJobCmd(mode, id) })
	if qerr == nil {
		if m := matchJobs(active, id); len(m) > 0 {
			return JobList{Jobs: m}, nil
		}
	}
	// Anything other than "not in the queue" or "controller unreachable" is
	// a real failure: report it rather than masking it with sacct.
	if qerr != nil && !IsKind(qerr, KindNotFound) && !IsKind(qerr, KindUnreachable) && !IsKind(qerr, KindTimeout) {
		return JobList{}, qerr
	}

	finished, serr := c.sacctJobs(ctx, "look up job "+id+" in accounting", func(mode string) Command { return sacctJobCmd(mode, id) })
	if serr == nil {
		if m := matchJobs(finished, id); len(m) > 0 {
			list := JobList{Jobs: m}
			if qerr != nil && !IsKind(qerr, KindNotFound) {
				list.Warnings = append(list.Warnings, "active queue unavailable, showing accounting records: "+qerr.Error())
			}
			return list, nil
		}
	}
	switch {
	case qerr != nil && !IsKind(qerr, KindNotFound):
		return JobList{}, qerr
	case serr != nil:
		return JobList{}, &Error{
			Kind: KindNotFound, ExitCode: -1,
			Msg: fmt.Sprintf("job %s is not pending or running, and finished-job history could not be checked", id),
			Err: serr,
		}
	}
	return JobList{}, &Error{Kind: KindNotFound, ExitCode: -1,
		Msg: fmt.Sprintf("job %s not found in the queue or in accounting history", id)}
}

// matchJobs selects the records for id: an exact job ID match, else the
// raw (internal) ID, else every task of the array whose ID is id.
func matchJobs(jobs []Job, id string) []Job {
	var exact, raw, array []Job
	for _, j := range jobs {
		switch {
		case j.JobID == id:
			exact = append(exact, j)
		case fmt.Sprint(j.RawJobID) == id && j.ArrayJobID == 0:
			raw = append(raw, j)
		case j.ArrayJobID > 0 && fmt.Sprint(j.ArrayJobID) == id:
			array = append(array, j)
		}
	}
	switch {
	case len(exact) > 0:
		return exact
	case len(array) > 0:
		return array
	}
	return raw
}

// Health reports which commands exist, the Slurm version and parsing mode,
// and whether slurmctld and slurmdbd respond. It never fails: problems are
// reported in the result.
func (c *Client) Health(ctx context.Context) Health {
	c.mu.Lock()
	detected := c.detected
	c.mu.Unlock()
	if !detected {
		c.Detect(ctx)
	}

	h := Health{Commands: c.bins.Info(), CheckedAt: c.now().UTC()}
	for _, ci := range h.Commands {
		if !ci.Found {
			h.MissingCommands = append(h.MissingCommands, ci.Name)
		}
	}
	c.mu.Lock()
	h.SlurmVersion = c.versionString()
	h.ParseMode, h.ParseModeReason = c.mode, c.modeReason
	c.mu.Unlock()
	if h.ParseMode == ModeJSON {
		h.TextFallbacks = c.TextFallbacks()
	}

	var wg sync.WaitGroup
	wg.Go(func() { h.Controller = c.controllerStatus(ctx) })
	wg.Go(func() { h.Accounting = c.accountingStatus(ctx) })
	wg.Wait()
	return h
}

func (c *Client) controllerStatus(ctx context.Context) ServiceStatus {
	cmd := pingCmd()
	if !c.bins.Has(cmd.Name) {
		return ServiceStatus{Status: StatusUnknown, Detail: c.bins.NotFoundError(cmd.Name).Error()}
	}
	// scontrol ping exits non-zero when a controller is down but still
	// prints the status, so parse stdout before looking at the exit code.
	res, err := c.exec.Run(ctx, cmd)
	if err != nil {
		return ServiceStatus{Status: StatusDown, Detail: err.Error()}
	}
	if up, summary, perr := ParsePing(res.Stdout); perr == nil {
		if up {
			return ServiceStatus{Status: StatusUp, Detail: summary}
		}
		return ServiceStatus{Status: StatusDown, Detail: summary}
	}
	if res.ExitCode != 0 {
		return ServiceStatus{Status: StatusDown, Detail: commandError(cmd.Name, cmd.Args, res, "ping the controller").Error()}
	}
	return ServiceStatus{Status: StatusUnknown, Detail: "unrecognised scontrol ping output: " + excerpt(res.Stdout, 200)}
}

func (c *Client) accountingStatus(ctx context.Context) ServiceStatus {
	_, err := c.run(ctx, sacctHealthCmd(c.now().In(c.loc)), "query accounting")
	switch {
	case err == nil:
		return ServiceStatus{Status: StatusUp, Detail: "sacct queries succeed"}
	case IsKind(err, KindCommandNotFound):
		return ServiceStatus{Status: StatusUnknown, Detail: err.Error()}
	case strings.Contains(err.Error(), "accounting storage is disabled"):
		return ServiceStatus{Status: StatusDisabled, Detail: err.Error()}
	}
	return ServiceStatus{Status: StatusDown, Detail: err.Error()}
}

// SubmitJob submits a batch job with sbatch and returns its ID.
func (c *Client) SubmitJob(ctx context.Context, r SubmitRequest) (SubmitResult, error) {
	logAttrs := []any{"action", "submit_job", "job_name", r.JobName, "partition", r.Partition,
		"nodes", r.Nodes, "ntasks", r.NTasks, "time_limit", r.TimeLimit, "working_directory", r.WorkDir,
		"output", r.Output, "script_path", r.ScriptPath, "script_bytes", len(r.Script)}
	res, err := c.submit(ctx, r)
	if err != nil {
		c.logger.Info("slurm action failed", append(logAttrs, "error", err)...)
		return SubmitResult{}, err
	}
	c.logger.Info("slurm action succeeded", append(logAttrs, "job_id", res.JobID)...)
	return res, nil
}

func (c *Client) submit(ctx context.Context, r SubmitRequest) (SubmitResult, error) {
	if err := ValidateSubmit(r); err != nil {
		return SubmitResult{}, err
	}
	if r.ScriptPath != "" {
		fi, err := c.stat(r.ScriptPath)
		if err != nil {
			return SubmitResult{}, invalidInput("script_path %q cannot be used: %v", clip(r.ScriptPath), err)
		}
		if !fi.Mode().IsRegular() {
			return SubmitResult{}, invalidInput("script_path %q is not a regular file", clip(r.ScriptPath))
		}
	}
	cmd := sbatchCmd(r)
	res, err := c.run(ctx, cmd, "submit the job")
	if err != nil {
		return SubmitResult{}, err
	}
	id, cluster, perr := ParseSbatch(res.Stdout)
	if perr != nil {
		return SubmitResult{}, parseError(cmd.Name, cmd.Args, ModeText, res.Stdout, perr)
	}
	out := SubmitResult{JobID: id, Cluster: cluster}
	_ = forEachLine(res.Stderr, func(_ int, line string) error {
		out.Warnings = append(out.Warnings, sanitizeText(strings.TrimSpace(line)))
		return nil
	})
	return out, nil
}

// CancelJob cancels a pending or running job with scancel. The job must be
// in the active queue: cancelling a finished or unknown job is an error,
// because scancel itself reports success for unknown IDs in some releases.
func (c *Client) CancelJob(ctx context.Context, id string) (CancelResult, error) {
	res, err := c.cancel(ctx, id)
	if err != nil {
		c.logger.Info("slurm action failed", "action", "cancel_job", "job_id", id, "error", err)
		return CancelResult{}, err
	}
	c.logger.Info("slurm action succeeded", "action", "cancel_job", "job_id", id, "previous_state", res.PreviousState)
	return res, nil
}

func (c *Client) cancel(ctx context.Context, id string) (CancelResult, error) {
	if err := ValidateJobID(id); err != nil {
		return CancelResult{}, err
	}
	active, err := c.activeJobs(ctx, "look up job "+id, func(mode string) Command { return getJobCmd(mode, id) })
	if err != nil && !IsKind(err, KindNotFound) {
		return CancelResult{}, err
	}
	var target *Job
	for _, j := range matchJobs(active, id) {
		if activeJobStates[j.State] {
			target = &j
			break
		}
	}
	if target == nil {
		if fin, ferr := c.GetJob(ctx, id); ferr == nil && len(fin.Jobs) > 0 {
			return CancelResult{}, &Error{Kind: KindInvalidRequest, ExitCode: -1,
				Msg: fmt.Sprintf("job %s has already finished (state %s); nothing to cancel", id, fin.Jobs[0].State)}
		}
		return CancelResult{}, &Error{Kind: KindNotFound, ExitCode: -1,
			Msg: fmt.Sprintf("job %s not found: it is not pending or running", id)}
	}
	if _, err := c.run(ctx, scancelCmd(id), "cancel job "+id); err != nil {
		return CancelResult{}, err
	}
	return CancelResult{
		JobID:         id,
		PreviousState: target.State,
		Message:       fmt.Sprintf("cancellation of job %s requested (it was %s)", id, target.State),
	}, nil
}

// DrainNode sets a node to DRAIN: running jobs finish, no new jobs start.
// It returns the node's state afterwards.
func (c *Client) DrainNode(ctx context.Context, name, reason string) (NodeActionResult, error) {
	res, err := c.drain(ctx, name, reason)
	if err != nil {
		c.logger.Info("slurm action failed", "action", "drain_node", "node", name, "reason", reason, "error", err)
		return NodeActionResult{}, err
	}
	c.logger.Info("slurm action succeeded", "action", "drain_node", "node", name, "reason", reason, "state", res.Node.State)
	return res, nil
}

func (c *Client) drain(ctx context.Context, name, reason string) (NodeActionResult, error) {
	if err := ValidateNodeName(name); err != nil {
		return NodeActionResult{}, err
	}
	r, err := ValidateReason(reason)
	if err != nil {
		return NodeActionResult{}, err
	}
	if _, err := c.GetNode(ctx, name); err != nil {
		return NodeActionResult{}, err
	}
	if _, err := c.run(ctx, drainCmd(name, r), "drain node "+name); err != nil {
		return NodeActionResult{}, err
	}
	return c.nodeAfterAction(ctx, name, fmt.Sprintf("node %s set to DRAIN: running jobs will finish, no new jobs will start", name))
}

// ResumeNode returns a drained or down node to service. It returns the
// node's state afterwards.
func (c *Client) ResumeNode(ctx context.Context, name string) (NodeActionResult, error) {
	res, err := c.resume(ctx, name)
	if err != nil {
		c.logger.Info("slurm action failed", "action", "resume_node", "node", name, "error", err)
		return NodeActionResult{}, err
	}
	c.logger.Info("slurm action succeeded", "action", "resume_node", "node", name, "state", res.Node.State)
	return res, nil
}

func (c *Client) resume(ctx context.Context, name string) (NodeActionResult, error) {
	if err := ValidateNodeName(name); err != nil {
		return NodeActionResult{}, err
	}
	if _, err := c.GetNode(ctx, name); err != nil {
		return NodeActionResult{}, err
	}
	if _, err := c.run(ctx, resumeCmd(name), "resume node "+name); err != nil {
		return NodeActionResult{}, err
	}
	return c.nodeAfterAction(ctx, name, fmt.Sprintf("node %s resumed", name))
}

// nodeAfterAction re-reads a node after an update. If that read fails the
// action still succeeded, so the message says so instead of returning an
// error.
func (c *Client) nodeAfterAction(ctx context.Context, name, msg string) (NodeActionResult, error) {
	n, err := c.GetNode(ctx, name)
	if err != nil {
		return NodeActionResult{Node: Node{Name: name}, Message: msg + " (could not read the new state: " + err.Error() + ")"}, nil
	}
	return NodeActionResult{Node: n, Message: msg}, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
