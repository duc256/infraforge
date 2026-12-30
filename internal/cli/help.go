package cli

const usage = `InfraForge - local infrastructure compiler and benchmark engine

Describe an architecture in JSON. InfraForge starts it in Docker on this
computer, measures it under load, removes it and writes a report.

Usage:
  infraforge <command> [arguments] [options]

No Docker needed:
  validate <experiment.json>       Check an experiment
  plan <experiment.json>           Show what a run would start
  compare <a.json> <b.json>        Compare two completed results

Docker needed:
  doctor                           Check Docker, Compose and capacity
  run <experiment.json>            Provision, measure, clean up and report
  repeat <experiment.json>         Repeat a run and summarize the variation
  observe-idle <experiment.json>   Diagnostic: observe without traffic
  cleanup <run-dir>                Remove what an interrupted run left behind

Other:
  help [command]                   Show this help, or one command's options
  version                          Show version and build origin

First steps:
  infraforge doctor
  infraforge run examples/smoke.json

Bounds: 500 users, 6000m CPU and 8192 MiB per experiment, 250000 requests;
doctor 30 s, image build 10 min, readiness 120 s, recovery after load 10 s,
cleanup 60 s.

Exit codes:
  0    executed, even if the success criteria were not met
  1    the execution failed, or its cleanup did
  2    invalid arguments, experiment or comparison input
  130  cancelled
`

const (
	outHelp = `  --out <dir>      Parent of the new run directory (default "runs")
`
	sourceHelp = `  --source <dir>   For InfraForge developers: build the reference services from
                   this checkout instead of the source inside the executable
`
	measureHelp = outHelp + `  --keep-attempts  Also store every request's timing
                   (diagnostics/attempts.csv.gz)
  --no-monitor     Do not observe container resources, to assess the overhead of
                   monitoring
` + sourceHelp
)

// commandHelp describes one command each.
var commandHelp = map[string]string{
	"doctor": `Usage: infraforge doctor [--source <dir>]

Checks that Docker answers, runs Linux containers, has a supported Compose and
how much CPU and memory it has. Creates nothing.

` + sourceHelp,
	"validate": `Usage: infraforge validate <experiment.json>

Checks an experiment against the shared contract and this computer's safety
limits. Prints every problem found. Does not need Docker.
`,
	"plan": `Usage: infraforge plan <experiment.json> [--json]

Shows the services, limits and totals a run would use. Starts nothing.

  --json           Print the plan as JSON only
`,
	"run": `Usage: infraforge run <experiment.json> [options]

Starts the architecture in new, isolated containers, applies the load, removes
everything and writes <out>/<run-id>/result.json. The first run downloads the
base images. Press Ctrl+C once to cancel; wait for the cleanup to finish.

` + measureHelp,
	"repeat": `Usage: infraforge repeat <experiment.json> [--count <n>] [options]

Performs complete, separate runs one after another and writes a summary to
<out>/series-<id>/series.json.

  --count <n>      Repetitions, 2 to 20 (default 5)
` + measureHelp,
	"compare": `Usage: infraforge compare <a.json> <b.json> [--json]

Compares B to A. Both must be result.json files of completed runs. Lists what
changed in the configuration and the environment, and what limits the
conclusion. Does not need Docker.

  --json           Print the comparison as JSON only
`,
	"cleanup": `Usage: infraforge cleanup <run-dir>

Removes the containers, networks and volumes of exactly one interrupted run.
Refuses a run that is still active. Never touches other Docker resources.
`,
	"observe-idle": `Usage: infraforge observe-idle <experiment.json> [options]

Diagnostic: starts the architecture, sends no traffic and observes it. Writes
idle.json, which is not a measured result.

  --settle <s>     Seconds to wait first, 0 to 60 (default 10)
  --duration <s>   Seconds to observe, 5 to 120 (default 30)
` + outHelp + sourceHelp,
}
