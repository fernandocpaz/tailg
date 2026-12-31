# tailg

Human-friendly Kubernetes log tailing, built in Go.

`tailg` follows logs across deployments, stateful sets, daemon sets, jobs, and
pods by calling your configured `kubectl`. It adds a full-screen filter, shared
filtering across Windows Terminal panes, pod resource inspection, heartbeat
diagnostics, namespace health monitoring, troubleshooting bundles, and bounded
structured diagnostics for scripts and AI agents.

## Road Runner startup animation

Running `tailg` in an interactive terminal plays a compact (22-column,
6-row), full-color pixel-art Road Runner running all the way across the screen:
it enters from the left and exits on the right in approximately **600ms**
regardless of terminal width. The splash contains **only the animation**:
no title, status text, or on-screen instructions. Press any key to skip;
Ctrl+C still quits. Terminals narrower than 22 columns or shorter than 6 rows
go straight to the picker. The animation runs only on the first picker entry,
never for scripts, subcommands, or redirected output. Use `tailg --no-intro`
to disable it.

## Adaptive terminal colors

Tailg detects the terminal's foreground and background at startup and adjusts
highlighting for readable contrast. Selections, search matches, menu shortcuts,
errors, warnings, INFO text, status tables, and direct log streaming share the
same palette. Text targets at least 4.5:1 contrast in truecolor and 256-color
terminals; INFO remains quieter than bold severity labels.

On macOS/Linux, detection uses bounded OSC 10/11 queries. On Windows, it reads
the current console attributes and color table, including custom color schemes.
If detection is unavailable, it uses `COLORFGBG` when supplied, then a dark
fallback. Detection happens before the terminal UI starts. Restart tailg after
changing your terminal scheme. Sixteen-color terminals use reverse video for
highlights because their color slots can be customized.

Logs from earlier local calendar days appear faded in the live/search timeline,
retained error view (F3), and request trace. Today's logs keep their normal
intensity. Severity colors and search highlights remain visible, and selecting
an older row restores its normal intensity. Unknown or future dates are not
faded; `--no-color` disables the effect.

Override detection when needed (also inherited by child panes):

```sh
tailg --theme light
tailg --theme dark
tailg --theme auto
tailg example-app apollo --no-live-filter --theme light
tailg example-app apollo --no-color
```

## Namespace network review

```sh
tailg --network
tailg --network --namespace apollo --context tkgs-qa
tailg --network --namespace apollo --no-live-filter
tailg --network --namespace apollo --no-live-filter > network-review.txt
tailg --network --namespace apollo --output json --max-bytes 2097152
```

`--network` reviews the entire selected namespace. With no namespace/context
flags it uses your active kubeconfig context and namespace. It never changes
cluster resources or runs traffic probes. In a terminal it opens a full-screen
review that refreshes every 15 seconds; redirected output, `--no-follow`, or
`--no-live-filter` produces one plain-text snapshot.

| Key | View or action |
| --- | --- |
| `1` / `2` / `3` / `4` | Routes / Services / Policies / Events |
| `Tab` / `E` | Next view / Events |
| `Enter` | Details and related events in a modal |
| `↑↓`, `PgUp/PgDn`, `Home/End` | Navigate or scroll full details |
| `/` / `W` | Text filter / show REVIEW and UNKNOWN entries |
| `R` / `Esc` / `Q` | Refresh / close details or quit / quit |

Ingress and Contour HTTPProxy rows connect host/path conditions and delegated
include chains to Service ports and backend pods. Details include controller
status, ingress class, published addresses, TLS secret references, endpoint
addresses, and Service selectors. Checks identify missing Services/ports,
selectors matching no pods, and ports with no ready, non-terminating endpoints.
Endpoint readiness is checked per Service port, with pod endpoints deduplicated
across IPv4/IPv6. Selectorless/ExternalName Services and
`publishNotReadyAddresses` receive separate handling.

The events view shows retained events for namespace Pods, Services, Ingresses,
HTTPProxies, EndpointSlices, and NetworkPolicies, including pod sandbox/CNI
failures. A resource's detail modal narrows events to that route and its related
backends. Policies show their selected pods and full rules for review; effective
allow/deny is not inferred. HTTPProxy includes outside the selected namespace
are listed as UNKNOWN and are not fetched.

`OK` means the displayed configuration checks passed; it does not verify DNS,
certificate validity, a TLS handshake, actual HTTP responses, CNI policy
enforcement, or controller/node events in other namespaces. Secret contents are
not read. Missing optional APIs (including Contour), RBAC restrictions, invalid
responses, and timeouts are shown as INCOMPLETE while other sources remain
available. A plain snapshot exits with status 1 if any source was unavailable;
otherwise it exits 0 even when REVIEW findings exist.

For AI agents, `--output json` or `--output ndjson` returns a bounded
`tailg.network/v1` report with resource IDs, related objects, findings, events,
source coverage, aggregate counts, and explicit limitations. NDJSON emits one
complete snapshot per line. `--max-bytes` defaults to 2 MiB (4 KiB–16 MiB).
Verbose details are shortened first; any omitted evidence sets `truncated`
and incomplete coverage while keeping the original summary counts. Structured
output uses best-effort credential redaction and strips terminal controls.
It exits 0 for complete configuration checks, 1 for REVIEW findings or warning
events, and 3 for unknown, incomplete, or truncated evidence. These structured
exit codes differ from the existing plain network snapshot described above.

Implementation references: [Kubernetes EndpointSlices](https://kubernetes.io/docs/concepts/services-networking/endpoint-slices/),
[Contour HTTPProxy API](https://projectcontour.io/docs/main/config/api/), and
[Kubernetes NetworkPolicies](https://kubernetes.io/docs/concepts/services-networking/network-policies/).

## Requirements

- Go 1.25 or a prebuilt release binary
- `kubectl` installed and configured
- Windows Terminal for `--split-panes`, `--tile-windows`, and namespace tabs
- Optional: `git` for repository inspection offered during interactive status checks

## Install

### Latest complete release

With Go 1.25 or newer installed:

```sh
go install github.com/fernandocpaz/tailg/cmd/tailg@latest
tailg version
```

Use the same command to update. Every tested update merged into `main`
automatically publishes a new stable release, so `@latest` follows released
features. Go's module proxy can briefly cache an older version immediately
after publication; rerun the command after it refreshes.

### Startup update check and self-update

Interactive application pickers and live log views check GitHub's latest stable
release in the background once per session. When a newer version is available,
a modal offers **Later** (focused by default) or **Update & restart**. Press `U`
to update, or `Esc`/`Enter` to continue with your installed version. A pending
update waits for an existing selection/detail modal to close. Offline, timed-out,
or rate-limited checks do not block startup; help, version commands, scripts,
structured output, and child panes do not open update prompts.

Manual checks and updates do not require Go or kubectl:

```sh
tailg update --check
tailg update
```

The updater downloads the binary matching the running OS/architecture, checks
its GitHub SHA-256 digest and reported version, then replaces the executable at
its current location. It preserves executable permissions and restores the
original if replacement fails. Startup updates restart with the original
arguments; `tailg update` installs and exits so the next launch uses the new
version. The install directory must be writable. A failed update leaves the
current session available and shows the version-pinned `go install` fallback.
Windows may retain the previous locked image until the session exits; updater
backups older than one day are removed on a later check.

Disable startup checks with `tailg --no-update-check` or set
`TAILG_NO_UPDATE_CHECK=1`. Untagged development builds skip automatic offers;
`tailg update` can still explicitly install the latest stable release.

If `tailg` is not found after installation, add Go's installed-binary directory
to your `PATH`. On Linux or macOS, run this in your terminal and add the same
line to your shell startup file (`~/.bashrc` or `~/.zshrc`) to make it permanent:

```sh
export PATH="$(go env GOPATH)/bin:$PATH"
tailg version
```

On Windows PowerShell, run this for the current session, then add the path
printed by `Join-Path (go env GOPATH) 'bin'` to your user `Path` environment
variable to make it permanent:

```powershell
$tailgBin = Join-Path (go env GOPATH) 'bin'
$env:Path += ";$tailgBin"
tailg version
```

### New machine without Go

1. Install Go 1.25 or newer using the official [Go downloads](https://go.dev/dl/)
   and [OS-specific installation instructions](https://go.dev/doc/install).
   Use the Windows MSI, macOS package, or Linux archive for your architecture.
2. Open a new terminal and verify `go version` reports Go 1.25 or newer.
3. Run the `@latest` install command above, add Go's binary directory to
   `PATH` as shown for your OS, and verify with `tailg version`.
4. Install and configure `kubectl` and Kubernetes credentials before using
   Tailg against a cluster.

If you do not want to install Go, download a prebuilt binary for your OS and
architecture from [the latest GitHub release](https://github.com/fernandocpaz/tailg/releases/latest)
and put it on your `PATH`. Release binaries report their version and build time.

## Usage

```sh
tailg example-app default
tailg deployment/example-app default
tailg example-app default --since 4d
tailg example-app default --no-follow
tailg example-pod -n default -f log1.ndjson
tailg example-app default --include 'request_id=12345'
tailg example-app default --exclude 'debug|trace'
tailg example-app default --buffer-lines 100000
tailg
tailg 'example-*' default --tile-windows
tailg 'web-api,job-worker' default --split-panes
tailg --namespace default
tailg --status --namespace default
tailg --status 20 --namespace default
tailg --versions
tailg --versions --context tkgs-qa --context tkgs-dev
tailg example-app default --dump
tailg deployment/example-app default --deployment-dump
tailg troubleshoot example-app default
tailg issues example-app default
tailg diagnose example-app default --output ndjson
```

Running `tailg` with no target opens the interactive application picker in the
current Kubernetes namespace. The picker uses the full terminal screen and
restores the shell when you leave. Context (`C`) and namespace (`N`) stay at
the top; **Inspect** groups Changes (`H`), Events (`E`), Incident timeline
(`I`), node diagnostics (`D`), and workload charts (`F9`), beside **Watch**
and the monitor (`M`). Row actions stay at the bottom, with Run now (`X`)
shown when a CronJob is highlighted. Press `?` for scrollable keyboard help.
Columns adapt to the terminal width; the highlighted workload's summary appears
above the footer. `PgUp`/`PgDn` move through the list and `Home`/`End` jump to
the first/last row. The picker resizes with the terminal.

The application list shows the number of distinct detected sidecars per
workload in **SIDECARS**, or as `[n sc]` in a narrow terminal. Press `P` to
see sidecar names on each pod row, with a count where space is limited.
Tailg detects Kubernetes-native
sidecars (`initContainers` with `restartPolicy: Always`) and legacy Istio and
Linkerd sidecars identified by injector annotations. Other regular containers
remain available for logs under their container names.

Press **P**, highlight a pod, then press **D** to view its color-coded
`kubectl describe` output. This uses the highlighted pod even when other pods
are marked. Scroll with **↑/↓**, **PgUp/PgDn** or **Home/End**. **R** reloads
the same pod and **Esc** returns to the list with your marks intact.
On the application screen, **D** opens node diagnostics for rows with pods.
Pod descriptions can include literal environment values. Review them before sharing.

Native sidecars are included when opening logs. To read one sidecar's logs,
use the existing `--container` filter with its name:

```bash
tailg pod/my-pod --namespace apollo --container '^linkerd-proxy$'
```

### Scaled-down workloads and replica controls

The picker lists Deployments and StatefulSets without pods below the newest
20 applications. Gray **Scaled Down** (0/0) means the controller requests zero
replicas. Red **Unavailable** (for example, 0/2) means replicas were requested
but no pods are present. The image comes from the pod template. Deployment
age uses the latest owned ReplicaSet creation time when available, otherwise
the controller creation time. Press **D** to describe the controller and see
retained events, or **E** for namespace events. Log actions and pod health
scans skip empty rows. The list refreshes automatically.

Highlight an application or press **P** and highlight an exact pod. Press
**+** to add one desired replica or **-** to remove one, including 0 → 1 and
1 → 0. Review the context, namespace, controller and replica counts. **Y**
confirms once. **Esc** or **N** cancels. Scaling to zero stops all replicas.
Marked rows do not affect the target. Kubernetes chooses which pods to remove.

Scaling requires a single verified Deployment or StatefulSet. For mixed app
labels, choose an exact pod. Standalone pods and Jobs cannot be scaled here.
Discovery uses list access to deployments, statefulsets and replicasets.
Scaling uses your kubectl credentials and requires access to the controller
and its scale subresource. A changed resource version or desired count blocks
the request. Refresh and review the new state before trying again. Autoscalers
and GitOps controllers may override a manual change.

### CronJobs

The picker also lists **all CronJobs**, including ones that have never run or
whose old Jobs/pods have been removed. CronJobs have their own section below
the newest 20 applications, with schedule, time zone, suspension state, active
Job count, retained pod count, and last scheduled run (`never` when absent).
If `.spec.timeZone` is unset, the schedule uses the controller's local time
zone, shown as `controller local`. Use the arrow keys to scroll to every
CronJob; highlighting a row shows its full schedule and last scheduled date.

Highlight a CronJob and press **X — Run now** to open a centered terminal modal
over the dimmed application list. It shows the CronJob, context, namespace,
schedule, suspension state, and active Jobs. **Cancel** is focused initially;
use `Tab` or `Left`/`Right` to select **Run now**, then `Enter`, or press `Y`
directly. `N` or `Esc` cancels and restores the current list selection.
While the modal is open, keys operate the modal; `Up`/`Down` scroll long details
in smaller terminals. The schedule and suspension setting stay unchanged. Manual
runs bypass the schedule and CronJob concurrency policy, so the confirmation
shows whether the CronJob is suspended or already has active Jobs.
The picker refreshes after creation; press `R` as the pod starts, then `Enter`
to open retained pod logs. With no retained pods, `Enter`/`Space` shows guidance
to run the CronJob instead of opening unrelated namespace logs. `X` runs only
the highlighted CronJob, regardless of checked applications.

CronJob discovery requires permission to list `cronjobs` and `jobs`; running
one requires reading that CronJob and creating `jobs`. Discovery failures
show an inventory warning while the existing applications stay available.
Failed or timed-out creates are not retried automatically: check the displayed
Job name before trying again to avoid duplicate execution.

Press **H — Changes**, **E — Events**, or **I — Incident timeline** in the main application picker to
open a namespace-wide activity modal. These views preserve the highlighted and
checked applications. Collection starts when the picker opens, refreshes every
15 seconds after the preceding scan finishes, and stops when you leave it.
It includes all workloads in the namespace, beyond the newest-20 application
list. Requests use the selected context and namespace explicitly.

**Recent changes** shows the last 24 hours of retained creation, ReplicaSet
rollout revision, container restart, and Job completion/failure timestamps.
While the picker remains open it also observes image changes, scaling, restart
requests, CronJob schedule/suspension changes, recreation, and removal. Exact
Kubernetes timestamps and tailg observation times are identified separately in
the details. Earlier image/configuration values cannot be reconstructed before
the first successful scan. The newest 1,000 changes are retained in this picker
session. With `M` monitoring enabled, the timeline also adds timestamped log
error-count markers for the displayed applications; those markers do not cover
unmonitored workloads or establish causation.

**Incident timeline (I)** combines the last 24 hours of retained change records,
Kubernetes Warning events, and optional error-count observations from monitoring
(`M`) into one newest-first view. Unlike the separate H and E views, timeline
entries are interleaved chronologically. Press **W** to show or hide Normal
Kubernetes events. Open a warning or log-error observation with **Enter** to
see up to three preceding changes within 15 minutes for the same verified
controller chain (e.g., Pod → ReplicaSet → Deployment), along with source
provenance. This is contextual evidence only, **not proven causation**. The
linker never guesses owners based on pod naming patterns; if there is no
unambiguous controller or no prior same-workload change, it reports none.

Kubernetes Event series are aggregated: their latest occurrence appears on the
timeline, while change associations use the first available occurrence to avoid
mistaking a later repeat for the beginning of a failure. Exact Kubernetes
timestamps are distinguished from when Tailg happened to notice a change or
error during this picker session. Log markers appear only for displayed apps
actively monitored with `M`; no new log collection is started by `I`.
Retained Kubernetes events and change evidence may be incomplete because of
RBAC, expired retention, incomplete inventory, or starting monitoring late.
Source errors stay visible, and the view remains read-only.

### Workload node diagnostics (D)

In the application picker, highlight a workload with active pods and press **D**
to investigate **only its current pods and their assigned nodes**. Tailg reads
one namespaced pod inventory, then gets up to six assigned node objects by
name using the selected Kubernetes context. No cluster-wide node inventory,
all-namespaces pod listing, or Kubernetes write operation is required.

The modal shows each pod's phase, restarts, OOMKilled last/current container
termination, container waiting reasons (including CrashLoopBackOff), Ready
status and assigned node. For each node, it reports Kubernetes **Ready**,
**MemoryPressure**, **DiskPressure**, and **PIDPressure** conditions,
unschedulable state, taints, allocatable CPU/memory, and optional current node
CPU/memory usage. When usage is available, Tailg highlights readings at or
above 90% of allocatable capacity; an instantaneous utilization percentage
does **not** prove throttling or that a specific pod caused pressure.

Use arrows, PgUp/PgDn, Home/End to inspect long reports; **R** reloads without
overlapping a pending query; **D** or **Esc** closes while preserving the
application selection. The feature is read-only and can be used without **M**.
Node object visibility may require Kubernetes RBAC allowing `get nodes`;
the optional node metrics endpoint may require additional permission and a
running Metrics Server. Inaccessible or stale evidence is labeled
**INCOMPLETE**, not as zero usage or a healthy node. Reports are point-in-time,
limited to six assigned nodes, and do not assert the root cause of failures.

**Kubernetes events** shows Normal and Warning events, newest first, with reason,
affected object, occurrence count, first/last occurrence, source, and the complete
message. It retains the newest 500 entries returned by the cluster and displays
the total. Event history is limited by Kubernetes retention.

Use `Up`/`Down`, `PageUp`/`PageDown`, or `Home`/`End` to navigate; `Enter` opens
full, wrapped details. `/` filters by object, reason, or message (`Enter` applies,
`Ctrl+U` clears); `W` toggles warnings in Events; `R` refreshes immediately;
`H`/`E`/`I` switches views. `Esc` returns from details to the list, then to the
namespace picker. The modals resize with the terminal.

Activity discovery uses read-only list requests for deployments, StatefulSets,
DaemonSets, ReplicaSets, pods, CronJobs, Jobs, and events, with at most four
requests in flight. Permission failures and collection errors show as incomplete
sources, with full errors available in Details. Successful sources remain usable;
failed lists retain their previous data and never count as resource deletions.

Press `M` in this main application list to toggle log monitoring (off by
default). When monitoring is on, tailg also refreshes CPU and memory every
**15 seconds** using the namespace-scoped Kubernetes Metrics API
(`metrics.k8s.io`). On terminals at least 120 columns wide, normal workload
rows include **CPU** (millicores) and **MEM** (MiB/GiB), aggregated across its
current pods and containers without double-counting replicas. The selected
workload also displays CPU/memory usage, configured resource limits, utilization
against limits, and requests when available. Usage at 80% or more of a known
limit is highlighted amber; at 95% or more, red. In the exact-pod modal, the
selected pod's CPU and memory are shown individually.

Metric readings require Metrics Server and RBAC access to the pod metrics API;
`kubectl get pods` access is additionally needed for requests/limits. Missing
metrics, incomplete replica coverage, and permission errors display as
unavailable (`—`), never as zero consumption or an application health issue.
The monitor still functions when metrics cannot be read. Monitoring off means
no resource polling.

Press `M` in this main application list to toggle log monitoring (off by
default). It scans all containers in every pod belonging to the displayed
applications immediately, then polls the previous minute of logs every 60
seconds. The menu always shows `M Monitor`, and the status line shows
`Monitor: OFF` or `Monitor: ON · every 1m`, scan progress, the last scan time,
and any failed pod scans.

Application names reflect the combined log activity of their pods: green for
clean activity, gray for little activity or incomplete clean scans, orange for
warnings, red for errors, and flashing red for at least five errors per minute
across the application. Warning trends compare consecutive scans. The cursor
and selection checkbox remain visible alongside these colors. Monitoring also
remembers each pod's most recent log entry. If that entry is an error/fatal
and no later entry arrives, the pod stays red during a three-minute waiting
period, then changes to **? Unknown / possibly unhealthy** (underlined amber).
The selected row explains the silence; a busy replica cannot hide a silent
replica's state. Later non-error log activity clears that pending state and
normal classification resumes; this indicates resumed logging, not proof of
recovery. Exception stack frames do not count as a new log entry. Failed log
reads preserve the last observation and remain visible as scan failures.
This history resets when monitoring is restarted, the scope changes, or the
pod is replaced; ordinarily quiet pods with no preceding error stay gray.
Monitoring also
works in the `P` exact-pod picker, where each pod has its own color. Press `M`
again to stop. The main list and exact-pod modal share monitoring; canceling a
selection modal keeps it running. Opening logs, quitting, or changing scope
cancels its active scan. Scans use at most
four concurrent workers with a 20-second timeout.

Press `C` in the picker to choose another
kubeconfig context, or `N` to choose a namespace in that context. The namespace
picker also accepts a typed name with `/` when listing namespaces is blocked by
cluster permissions. These switches last for this tailg session and do not
change the context or namespace used by other terminals.
Context, namespace, and exact-pod selection open as centered modals over the
dimmed application list in the same full-screen session. `Esc` closes a modal
without losing the main list's highlighted row, marked applications, or monitor
state (in **More**, the first `Esc` returns to frequent choices; while typing a
namespace, it first returns to the list). Loading and failure messages stay in
the modal; a scope change updates the application list in place. `R` refreshes
inventory in place and keeps surviving selections. Late replies from a canceled
selection or a previous context/namespace are ignored.
The current selection stays at the top of each picker, followed by the most
used choices (five rows total). Select **More** to browse less used choices. tailg remembers
usage locally when you open an application, and tracks namespaces separately
for each context.
After closing a log view, the picker returns in the selected context. Targets
may still be Kubernetes resources, app names, case-insensitive wildcard app
patterns such as `example-*`, or
comma-separated app names. The old standalone `*` picker target has been removed.
The namespace can be supplied positionally or with `--namespace`.
In the application picker, press `Space` to check multiple applications, then
`Enter` to open them. In Windows Terminal, a multi-selection automatically opens
one split pane per resolved pod; on other platforms the selected logs share the
combined live view. Application selections in the combined view follow new
replica pods after a rollout, and the selection stays checked when you return
to the picker. With nothing checked, `Enter` opens the highlighted application
as before. Uncheck applications and press `P` to choose individual pod names across applications instead:
`Space` checks pods, `A` toggles all pods for the highlighted application, and
`Enter` opens the checked pods, using the same automatic split-pane behavior.
Both pickers refresh their inventories automatically every five seconds, keeping
surviving selections and the highlighted row. New deployments and pods appear
without restarting tailg. Selected pod views (including split panes) keep the
chosen replica until it terminates or disappears, then follow one replacement
from its verified Deployment, StatefulSet, DaemonSet, or ReplicaSet. Standalone
pods and Job pods stay pinned; no unrelated application is substituted.
Switching context or namespace clears checked applications.
If credentials have expired, the picker shows the kubectl error so you can
press `C` to choose another context or log in and press `R` to retry.

tailg initially loads up to 500 visible lines per container before following
new logs. This is also true when `--since` is set: the time window limits
eligibility, but no longer turns the initial load into an unbounded download.
When include/exclude rules remove most of the raw Kubernetes tail, tailg
progressively scans older lines until it fills that visible history, reaches
retained history's beginning, or scans 2,000 lines by default (never more
than `--buffer-lines`; a larger explicit `--tail` remains respected).
Use `--tail -1` if an unrestricted initial history load is intentional.
Day values are converted for `kubectl`, so `--since 4d` becomes `--since 96h`.
The live TUI coalesces incoming records into small batches and formats only
the visible screen rows, keeping the interface responsive on busy pods.

Routine probe traffic matching `health|ready|live` is hidden by default, but
WARN/ERROR/FATAL probe logs remain visible so unhealthy checks aren't missed.
Repeat `--exclude` to hide additional patterns (including failures), use
`--include` to retain only selected lines, or pass `--no-default-exclude` to show
all probe lines. Structured JSON properties appended to readable text are hidden
unless `--detail` is set; explicitly labeled response bodies remain visible.

In the application picker or the **P** exact-pod selector, press **F** to open
marked rows (or the highlighted row when none are marked) and record live logs.
The file is created in your current directory, for example
`tailg-api-1_20261118_103000.123456789.ndjson`. Only entries with a Kubernetes
source timestamp at or after the F keypress are written; earlier history still
appears in the console but is excluded from the file. Entries without a source
timestamp are also excluded from this live capture. The absolute file path appears in a recording row above the logs and after
returning to the picker. Click the underlined path or **[Copy path]** to copy it,
or press **Ctrl+Y**. Long paths wrap; copying always uses the full path. While
recording, hold **Shift** when dragging to select terminal text. Recording ends when you leave
the log view. Multiple selected pods share one terminal and one file, with each
record identifying its pod and container. **Enter** continues to open logs as usual.

Use `tailg example-pod -f log1.ndjson` (or `--file log1.ndjson`) to keep the log
view open and append AI-readable newline-delimited JSON. Capture starts with
the initial history and continues as entries arrive. Each line is one
`tailg.log/v1` record with the Kubernetes UTC timestamp, context, namespace,
pod, container, and readable message. Severity, trace/span/request IDs, HTTP
status and duration are included when available. Exceptions stay with their
event, and the `raw` field preserves additional source details when the
formatted message differs. Common credential patterns are redacted and
terminal colors are stripped from the file.

Capture respects the same command-line filters and keeps the full text of long
lines. Scrolling and interactive searches do not change what gets recorded.
Use `--no-live-filter` for capture with plain console output or `--no-follow`
for a one-time snapshot. The file extension is optional.

### Historical Pods (A)

Press **A** in the Kubernetes application picker. To start collecting samples
for this context and namespace, choose **1** (24 hours), **2** (7 days) or
**3** (30 days). This saves the retention choice and starts monitoring.
Capture is off until you opt in. On future visits, **M** starts or pauses
monitoring. **F9** also starts monitoring when it opens charts.

| Key | Action |
| --- | --- |
| Enter | Open a pod's scans, then open the highlighted scan |
| ↑/↓, PgUp/PgDn, Home/End | Navigate lists and scroll log lines |
| ← / → | Read the older or newer scan from the same pod |
| R | Refresh the saved pod list |
| 0, then Y | Stop monitoring, disable storage and clear this scope's samples |
| Esc | Go back one level |

The list includes captured replicas from earlier deployments. Check the
image tags and UID to identify a rollout. **Absent** means the pod is missing
from the current inventory. **Replaced** means its name now has another UID.
The scan list shows local times, error and warning counts, failed reads and
partial captures. Kubernetes timestamps and container labels stay in the logs.

Tailg saves the existing one-minute monitor samples for the pods it scans.
The main picker covers displayed applications. The exact-pod picker uses its
pod list. Short-lived pods, the last lines before deletion, failed polls and
time away from the picker can leave gaps. Opening live logs or leaving the
picker stops monitoring. No background service runs after exit.

**Storage and privacy.** Raw logs may contain sensitive data. Compressed files
are unencrypted in the user cache under `tailg/pod-history`, separated by
context and namespace. Local reads work after Kubernetes access changes.
Each scan keeps up to 4 MiB per pod and 32 MiB overall, favoring the tail
when a pod exceeds its budget. The oldest scans expire first at 256 MiB
per scope or the selected age, whichever comes first. Cleanup runs when
that scope is scanned or its history is listed. Reducing retention can
remove older samples immediately.

#### Look up uncaptured pods with DynaR

Install and configure [DynaR](https://github.com/fernandocpaz/DynaR) on
your PATH. In Historical Pods, **B** opens its namespace picker even if
the local archive is empty. **D** opens the selected pod by exact name.
**W** cycles the Dynatrace lookback through 24 hours, 7 days and 30 days
independently of local retention. Check the cluster shown at the bottom.
It defaults to the kubeconfig context name. If they differ, set
`TAILG_DYNAR_CLUSTER` to the Dynatrace cluster name before starting Tailg.

DynaR uses its own credentials and queries logs already ingested and retained
by Dynatrace. Its name filter can include different UIDs that reused a name.
Exit DynaR to return to Tailg. Local polling can pause during this handoff.

### Embedded kubectl terminal (Ctrl+T)

Press **Ctrl+T** from the application picker or live logs. **T** also works
in the picker. Tailg keeps the picker or live logs visible and updating above
an interactive shell. The divider shows the context and namespace that
`kubectl` uses by default.

The terminal starts on the selected log line's pod and container. In the
picker it uses the highlighted workload and prefers a running replica.
The displayed target stays fixed as logs arrive. Press **←/→** to change
pods or **Tab / Shift+Tab** to cycle through containers, including sidecars.

| Opening shortcut | Action |
| --- | --- |
| `F1` / `F2` | Exec into the displayed container with `sh` / `bash` |
| `F3` | Describe the pod |
| `F4` | Show the pod's events in creation order |
| `F5` | Show the last 200 timestamped lines from the previous container instance |
| `F6` | Show CPU and memory usage per container |
| `F7` | List all pods in the namespace with node and IP details |

Press a shortcut to run it immediately, or type any command. After the
first input, keys go to the shell, including inside an exec session. Use
`exit` to leave the pod. Close and reopen the panel with `Ctrl+T` to choose
another shortcut. Exec requires a shell in the image and permission to
exec. CPU and memory use the Kubernetes Metrics API.

```sh
kubectl config current-context
kubectl get pods -o wide
kubectl get events --sort-by=.metadata.creationTimestamp
kubectl describe pod my-pod
exit
```

While the panel is open, keyboard input goes to the shell. Use **↑/↓** for
history, **PgUp/PgDn** to scroll through up to 2,000 lines of output, and
**Ctrl+C** to interrupt a command. Pipes and interactive commands such as
`kubectl exec -it my-pod -- sh` work inside the panel. Type `exit` to leave
the local shell or press **Ctrl+T** to end the session and close the panel.
Your Tailg filter and selections stay in place.

The shell uses PowerShell on Windows (requires ConPTY), and Bash or
`/bin/sh` on Linux, WSL and macOS. It skips user startup profiles and
exposes `TAILG_CONTEXT` and `TAILG_NAMESPACE`.

Tailg adds a temporary context to the shell's `KUBECONFIG` and removes it
when the shell closes. Opening it leaves your saved configuration unchanged.
Commands run with your normal permissions. Explicit flags can override the
defaults, and commands that edit kubeconfig or cluster resources can persist
changes. This shortcut is available only for Kubernetes log sources.

## AI-assisted error explanations (optional)

Press **A** on a full log entry. If AI is not configured, tailg opens the
**in-app guided setup wizard** automatically. If a configured provider rejects
a request or is unreachable, the same wizard appears with a plain-language
error and lets you update the connection. Press **S** in the detail inspector
to reopen setup at any time.

The wizard walks through selecting OpenAI, **Claude (Anthropic API)**, or another OpenAI-compatible API,
entering an API key (masked), choosing the model and optional endpoint,
selecting discovered local repository folders (or adding a folder), optionally
entering actual token prices / a spending allowance, and **testing the API
before saving**. The test sends only `Reply OK`, not the selected error or
source files. **Saving is a separate confirmation** after validation, and the
new settings take effect immediately without restarting tailg. The completed
settings load on future launches without asking the user to reenter them.

### Set up Claude

1. Open a full log entry and press **S** (or **A** if AI is not configured).
2. Choose **Claude (Anthropic API)** and press Enter.
3. Create an API key at <https://platform.claude.com/settings/keys>, enable API
   billing/credits, and paste the key into the masked field. A Claude chat
   subscription does not include API usage.
4. Leave **workspace ID** blank for a key scoped to one workspace. If the key
   covers multiple workspaces, copy the ID from
   <https://platform.claude.com/settings/workspaces>.
5. Keep the suggested model or enter an available Claude model ID from
   <https://platform.claude.com/docs/en/models/overview>. The endpoint is filled
   automatically; no client ID or client secret is needed.
6. Continue through the optional source folders, token prices and session allowance.
   Press Enter to **test**, then Enter to **save** after validation succeeds.

Claude uses Anthropic's native Messages API (`https://api.anthropic.com/v1/messages`).
Token usage, rate-limit headroom and optional local cost estimates appear in
the AI inspector. Press **S** again to edit the saved Claude configuration.

The wizard stores the API key unencrypted in the OS user configuration
directory, in `tailg/ai.json`. On Unix this file is restricted to the owner
(file mode 0600, containing directory owner-only). On Windows file access uses
the profile's normal file permissions. **This is a local user-only settings
file, not an OS credential vault**: anyone with privileged file access or
access to the same user profile could read the key. Use a scoped provider key
and follow your organization's rules for credential storage and log-data
sharing. The wizard never displays the full key, never passes it on the
command line, and never stores settings in your source-code checkout.
Press **Esc** at any step to cancel without saving.

For advanced setups, you can still use environment variables instead of the
wizard:

```sh
export TAILG_AI_API_KEY='your-api-key'
export TAILG_AI_MODEL='your-model'
export TAILG_AI_BASE_URL='https://api.openai.com/v1'
tailg --ai-repo "$HOME/src/PatientApi" --ai-repo "$HOME/src/EncounterService"
```

For native Claude without the wizard:

```sh
export TAILG_AI_PROVIDER='anthropic'
export ANTHROPIC_API_KEY='your-claude-api-key'
export TAILG_AI_MODEL='your-available-claude-model-id'
# Only for keys covering multiple workspaces:
# export ANTHROPIC_WORKSPACE_ID='your-workspace-id'
tailg
```

`TAILG_AI_API_KEY` takes precedence over `ANTHROPIC_API_KEY`, and
`TAILG_AI_WORKSPACE_ID` over `ANTHROPIC_WORKSPACE_ID`. Existing wizard-saved
settings take precedence over environment variables; use **S** to update them.
Configurations without a provider keep using OpenAI-compatible Chat Completions.

### Service-specific source repositories

On **A** in the full error inspector, tailg first identifies the selected
Kubernetes workload (controller identity, or pod-name fallback). Source
mappings are saved by **namespace/service**, and survive restarts in the
user-only `tailg/ai.json` settings file. A service in a different namespace
does not silently inherit another service's checkout.

If this service has **no mapping**, tailg asks before making any AI API call:

- Select one of the discovered local Git checkouts with arrows/Enter;
  press **A** to add an existing local folder manually (never modified).
- Press **C** to enter an HTTPS or SSH Git clone URL, then confirm. Git must
  already be installed and authentication available through your local Git
  setup (SSH agent or credential helper); credentials cannot be embedded
  in the URL. The clone is placed under the user's cache directory at
  `tailg/ai-repos/`, **never in any of your working repositories**.
- The clone automatically reads the remote's **advertised symbolic HEAD**
  with `git ls-remote --symref`, fetches just that branch, and saves the
  checked-out **branch and commit SHA** alongside the service mapping.
  If the default branch cannot be determined, cloning stops with an error
  rather than choosing `main` or `master` arbitrarily.
- Press **L** to analyze only the selected logs, without sending repository
  source excerpts. Cancel with **Esc**, with no paid request.
- Press **P** in the error detail view at any time to change the service's
  repository mapping. Existing clones are never reset or pulled; changing
  it can create another separately managed checkout.

A subsequent **A** for that service automatically uses only its saved
source folder; it does not read source mapped to unrelated services. If a
saved folder has disappeared, tailg prompts again. Existing `--ai-repo` and
`TAILG_AI_REPOS` remain for legacy log entries that lack a workload identity.

**Source revision:** The branch/commit are the snapshot of the clone or
local checkout at the time it was selected. tailg does not automatically
fetch remote changes or assume the currently deployed Kubernetes image was
built from that commit. To inspect a newer source revision, use **P** to
choose or clone it again.

Settings saved by the wizard take precedence over old environment variables
so a user can repair an outdated configuration in the UI. Source context
comes only from explicitly selected local checkouts. It sends up to three
bounded, matched source-code excerpts, omitting known secrets, config files,
dependency/build directories and symlinks. You can select no repositories
and use log-only explanations.

**Usage and cost:** The AI inspector shows provider-reported tokens per
request and in the current tailg process. Actual API pricing varies; the
wizard lets you enter real input/output prices per million tokens to estimate
spend. You may optionally specify a **local per-process** spending allowance
to prevent requests exceeding that allowance. The provider may return remaining
rate-limit requests/tokens via response headers, also displayed. None of these
numbers is the actual remaining **provider account credit**. A validation call
can incur a small charge. A new tailg process has a fresh local allowance.

**Privacy:** Pressing **A** sends the selected, redacted/truncated log detail
and matching excerpts from chosen repos to the provider. Redaction catches
common credentials but cannot guarantee removal of all secrets or sensitive
information, including patient data. Do not use this feature on protected
logs or code unless your organization's policy and your provider agreement
permit sharing it. The model's answer is a hypothesis, not a verified fix.

## On-demand security assessment (Alt+S)

In the live log viewer, highlight a log and press **Alt+S** to evaluate that entry
locally. Press **S** from inside a log-detail panel as well. The report lists
possible SQL injection, path traversal, cross-site scripting, shell command
injection, sensitive-endpoint probing, and unusual TRACE/TRACK method indicators.
Risk is an indicative 0–100 heuristic, not proof of an attack. HTTP status
codes alone (including 401, 403, 404 and 500) do not trigger a finding.

This feature is **read-only**, bounded to 64 KiB of source text, and sends no
data to AI or external services. It deliberately omits raw URLs and request
bodies from the assessment report, which can contain secrets or patient data.
The inspector considers **one event only**: it cannot determine IP-based request
rates, coordinated scans, or behavior across the log stream. If HTTP request
metadata is unavailable it reports insufficient context. Confirm suspected
attacks using ingress access logs and correlated requests.

The normal lowercase **s** is retained as a search-filter character. While
viewing a security assessment, press **S** or **Esc** to return to the original
log detail, or **Enter** to copy the report. AI explanation stays on **A**;
AI provider settings from the detail view have moved from **S** to **O**.

## Stream-wide security radar (F10)

Press **F10** from the live log viewer to open the new passive security
radar. It watches HTTP completion entries already flowing through the live
stream, and uses five *calendar-minute* buckets to detect repeated patterns:

- **AUTH-BURST**: at least 20 HTTP 401/403 responses from a source with 30+
  logged completions and a failure ratio of at least 60% in the window.
- **PATH-SCAN**: at least 20 HTTP 404 responses covering at least 12 distinct
  normalized paths from the same source, with at least half its observed
  requests returning 404.
- **WEB-SQLI / WEB-TRAVERSAL / WEB-XSS / WEB-COMMAND**: at least three
  repeated suspicious request-path indicators per source.
- **WEB-PROBE / WEB-METHOD**: five repeated sensitive-path or unusual-method
  indicators per source. With *unknown source*, the radar only reports
  repeated indicators aggregated per workload (at least five); it cannot
  attribute an authentication burst or scan to an individual client.

These are deterministic **heuristics, not proof of malicious activity**.
Some legitimate traffic (e.g., automated testing, crawlers, authentication
integration failures) can look suspicious. A source address must be parseable
from a server-reported field such as 'RemoteIpAddress', 'remote_addr', or
'client.ip'; Tailg deliberately does *not* trust 'X-Forwarded-For' or
'Forwarded' to identify the actor. Validate your own logging/proxy setup
before relying on the attribution; a load balancer may be the logged source.

**Scope and cost:** the radar runs only while Tailg follows the selected
pod streams. It neither fetches extra history nor adds Kubernetes watchers,
cluster permissions, external calls, files, or automatic blocking. It excludes
replayed, untimestamped, out-of-window, and transport-control events; logs
with neither status nor duration are not treated as completions. Counts can
be incomplete because of sampling, logging conventions, source selection,
proxy aggregation, log rotation, and disconnects. It cannot distinguish
two duplicated completion lines emitted by the application.

**Memory and privacy:** at most 96 source/workload groups per minute, 48
normalized 404 paths per group and 20 findings are displayed. Overflow is
shown explicitly, not silently treated as complete coverage. Only counters,
signal IDs, validated source addresses, and bounded normalized path sets are
held temporarily in memory: raw query strings, bodies, and credentials are
not retained by the radar. Only the **request path** is signature-scanned,
never an application exception payload. F10 leaves the ordinary log buffer
and filter unchanged. Press **F10** or **Esc** to close. The original
single-record **S** inspector remains available.

## Live view

Following logs opens the full-screen filter by default. Typing in the filter
searches both the live buffer and the complete history Kubernetes still retains
for the chosen time window. The live buffer retains at most 50,000 lines by
default; use `--buffer-lines` to choose a different positive limit. Interrupted
pod log streams reconnect automatically with a capped backoff.

Both full-screen and plain-text modes refresh live inventory every two seconds
by default (`--refresh-seconds` changes the interval). Pod UID, container ID, and restart
count changes restart the log connection even when the pod name stays the same.
New matching replicas are attached and removed pods are detached automatically.
A new container incarnation gets a fresh history cursor; existing buffered logs
and filters stay available.

In both modes, reconnects resume near the last received Kubernetes
timestamp instead of requesting the initial tail again. The overlap is checked
against previously delivered occurrences, so replayed lines do not reappear or
inflate Issue Radar counts. Reconnects read all retained logs after that position,
even when more lines arrived during a disconnect than the initial `--tail` limit.
Replay tracking is bounded to 4,096 timestamp/message identities per container;
untracked or undated lines are preserved even if they might be repeats. Kubernetes
log rotation can still remove history before it is recovered.

The header shows the service, namespace, pod count, and live connection state.
Below it, a source bar shows the full pod and container for the selected log,
wrapping long names. Before logs arrive, a single-pod view shows its pod name.
In multi-pod views, row identifiers include the workload name and replica suffix.
Log rows align timestamps, levels, and pod identifiers when space permits;
matching text is highlighted and complete-history search progress appears next
to the filter mode.

The log timeline inserts non-selectable local-calendar separators such as
`Today · 2026-09-18`, `1 day ago · 2026-09-17`, and
`2 days ago · 2026-09-16`. The active date remains visible when the viewport
starts inside a group, while live and paused views preserve their anchors.

When a CronJob's pod reaches Kubernetes phase `Succeeded`, its log stream
is marked **COMPLETED** rather than RECONNECTING/WAITING. A normal end of
`kubectl logs --follow` is not an Issue Radar error. The existing log history
remains inspectable without retrying a completed pod. When the same clean EOF
occurs on an active Deployment (or another running workload), the UI shows
**REATTACHING LOGS** in muted color instead of **RECONNECTING** and does not
create a STREAM issue or a red warning. The background stream manager keeps
trying to follow the logs, preserving the cursor. If kubectl reports an actual
error, **RECONNECTING** and Issue Radar still show that failure: the follower
no longer uses `--ignore-errors=true` to suppress transport failures. Application
log errors and warnings remain visible as issues regardless of stream state.
Press `F8` to inspect actual issue evidence; `F4` distinguishes REATTACHING
from RECONNECTING. A stream EOF does not establish whether the pod is healthy.
Pod inventory is required to confirm successfully completed Jobs.

The header also shows receipt age (`recv`) and the age of the last received log
(`log`) for a single stream. An old log received just now still shows its original
age. `WAITING` means no data has confirmed the current attempt; `QUIET` means no
line has arrived for 30 seconds and does not imply that the pod is unhealthy.
Filtered probe and heartbeat lines still count as stream activity. For multiple
streams, press `F4` to inspect each pod/container independently, along with replay
counts, queued events and live buffer usage. The ages continue updating while
the view is paused or the service is quiet.

| Key | Action |
| --- | --- |
| `Ctrl+T` | Open or close the embedded terminal below live logs. |
| `F1` | Toggle between context view and matching lines only |
| `F2` | Browse ConfigMaps and Secrets mapped into the pod |
| `F3` | Fetch the selected pod's complete retained ERR / FTL logs, grouped by date |
| `F4` | Inspect per-container log freshness, replay counts and buffer usage |
| `F5` | Open heartbeat diagnostics |
| `F6` | Follow the selected request's trace across the selected workloads |
| `F7` | Explain the selected pod's replica count and controller |
| `F8` | Open the Issue Radar for grouped errors and warnings |
| `F9` | Open rolling HTTP completion analytics and latency distributions |
| `F10` | Open rolling stream-wide suspicious-request detection (passive) |
| `Up` / `Down` | Move the selected log line |
| `PageUp` / `PageDown` | Move by one screen |
| `Home` / `End` | Jump to the start or resume live tailing |
| `Enter` | Inspect the full log entry and stack trace; press again to copy |
| `Alt+S` | Assess the selected log for suspicious request indicators; press `S`/`Esc` to return |
| `Esc` | Close the current detail panel |
| `Ctrl+C` / `Ctrl+Q` | Exit |

**Text selection and copy (Windows Terminal and other terminals):** tailg
does **not** capture the mouse by default. Drag to select text in log screens,
error inspectors, ConfigMaps, and other views, then use your terminal's Copy
shortcut (typically **Ctrl+Shift+C** in Windows Terminal).

Mapped resource details use a scrollable, wrapped full-document viewer with a
visible right-side scrollbar. Use **Up/Down**, **PageUp/PageDown**, or
**Home/End** to move without affecting native text selection. Press **M**
inside a mapped-resource detail to temporarily enable mouse-wheel scrolling
and clicking the scrollbar. While mouse mode is ON, hold **Shift** when
drag-selecting text (terminal support varies). Press **M** again to restore
normal selection; **Esc**, **F2**, and **Enter** (copy entire resource) also
turn off mouse tracking automatically. Mouse tracking is never enabled on
the regular log screen.

F1's matching-only mode and the filter text are synchronized across panes and
tiled windows launched by the same parent process. Secret values are decoded
only after you explicitly open the selected Secret.

Press `F3` to fetch all retained error/fatal entries directly from the selected
log row's pod (or the displayed pod when no row is selected). This reads every
container with `kubectl logs --tail -1`, without the live buffer, startup tail,
`--since`, or display filters. ERR and FTL are included, along with structured
ERROR/FATAL levels and adjacent exception/stack-trace lines. Repeated entries
stay separate and raw JSON/properties remain intact.

The results use the same local-calendar date groups as the log timeline:
`Today · YYYY-MM-DD`, `1 day ago · YYYY-MM-DD`, and older dates, with a sticky
date label while scrolling. Each error and its stack trace stay together.
Use `Up`/`Down`, `PageUp`/`PageDown`, or `Home`/`End` to read the complete text;
`R` reloads, `Enter` copies all results, and `F3`/`Esc` returns to the live view.
Loading is asynchronous and can be cancelled by closing the view. Collection
failures are shown alongside any available results. Kubernetes log rotation
limits the history that can still be retrieved.

The selected-log inspector includes adjacent exception and stack-trace lines
from the same pod/container, even when a filter hides those lines. It reloads
the entry from Kubernetes without the live buffer or `--tail` limits; selecting
a stack frame also finds the error header. A new timestamped/leveled/JSON entry
ends the block. Common .NET, Java and Python exception formats are recognized;
unrecognized unindented output stays separate.

Long lines and payloads wrap without ellipses, and log readers have no fixed
per-line size limit. Use `Up`/`Down`, `PageUp`/`PageDown`, or `Home`/`End` to read
the full entry. `Enter` copies all its text, including off-screen lines, after
loading finishes. `R` reloads the entry if the application is still writing it.
If retrieval fails or the selected log has rotated away, the inspector keeps
the buffered text and shows a warning. Text already shortened by the source
application (for example, a truncated `SqlPreview`) cannot be reconstructed.

Press `F8` for the Issue Radar, which continuously groups error levels,
HTTP 5xx responses, panics,
exceptions, timeouts, connection failures, retries, and stream interruptions.
It shows active issue and event counts without hiding the live logs. Select an
issue and press `Enter` to load its complete-history context. Issue text and
service names wrap without truncation. Use `Up`/`Down` to select an issue and
`PageUp`/`PageDown` to read an issue longer than the screen. HTTP requests
taking **more than 250 ms**, including successful responses, get a `SLOW` flag
and an endpoint group with counts, maximum duration, and a representative trace.
Obvious numeric, UUID, and long hexadecimal path IDs are grouped together.

The radar marks groups `NEW` when their first source timestamp is after the
session baseline; historical or undated records are `KNOWN`. Press `B` in the
radar to mark the currently retained groups known and start a new baseline;
press `C` to clear the groups. Baselines are local to the session and bounded
by the retained issue groups.

### Browse chart history (F9)

Both F9 views open on **LIVE** and load available history for the visible
window. **←** moves back one window, **→** moves forward, and **L** jumps
straight to live. The heading shows the local date and time range. You can
page back up to 24 hours. Monitoring and log streaming continue while you
inspect a past window.

Tailg requests timestamped logs for the selected workload or viewer sources
when you open a chart or change pages. Only records in the requested range
count. These reads are separate from the live buffer, filters and recording.
Rotations, replaced pods and logging policies can leave gaps. Each page read
is limited to 20 seconds and 32 MiB. **Incomplete logs** means a read failed
or reached a limit. Changing pages or closing F9 cancels pending reads.

### Workload CPU, memory and log-error charts from the picker (F9)

**You do not need to open the log viewer to see charts.** Start tailg,
highlight a running application, and press **F9** directly from the application
list. This opens a chart modal for the highlighted workload. If monitoring
was off, F9 automatically starts the existing **M** monitor. The initial view
may say "Collecting monitor samples..." until the Metrics API responds.
CPU and memory sampling uses the same namespace-scoped, 15-second metrics
polling already used by the application picker. A separate log scan collects
observed errors/warnings approximately once a minute.

- **1 / 2 / 3:** CPU millicore usage, memory MiB usage, or observed log
  error/warning counts; **G:** toggle the wide-screen chart grid; **Up/Down:**
  choose another running workload without closing the charts.
- **M:** start/stop monitoring; **F9 / Esc:** close the charts and return to
  the same highlighted application (monitoring continues unless stopped).
- Workload pages span 15 minutes. Tailg backfills warning and error counts
  from retained logs for the current pods. A minute with no log records and
  no monitor sample stays empty.
- While monitoring, Tailg saves workload CPU and memory totals under
  `tailg/charts` in the OS user cache, separately by context and namespace.
  Hourly files older than the 24-hour window are pruned on the next write
  for that scope. They contain workload names and measurements. Raw logs
  and HTTP paths stay out of this cache. **M** pauses new sampling and
  preserves history.

#### Optional CPU and memory history from Prometheus

On a first run, CPU and memory history needs a source that was already
collecting measurements. If the cluster has Prometheus, set
`TAILG_PROMETHEUS_SERVICE` to its `namespace/service[:port]` in your shell.
For example, for a service named `prometheus` with an HTTP port named `web`:

```bash
TAILG_PROMETHEUS_SERVICE=monitoring/prometheus:web tailg
```

Tailg uses the selected Kubernetes context and the service proxy. This needs
read access to `services/proxy` for that service. Use a single-cluster
Prometheus with standard `namespace`, `pod` and `container` labels. F9 reads
a two-minute CPU rate and working-set memory every 15 seconds in the range
query for the current pod names. Missing pods leave gaps. Local samples take
precedence. With the variable unset, only monitored CPU and memory samples
are available. No Prometheus query runs.

### Rolling HTTP analytics and charts in the live log viewer (F9)

Press **F9** in the live log viewer to open a local, read-only performance
dashboard powered by the Bubble Tea v1-compatible **ntcharts** renderer.
The dashboard combines retained pod logs for completed minutes with a
bounded in-memory history of live observations. Where both sources cover
one minute, it uses the bucket with more completions to avoid counting the
same traffic twice. The current minute comes from the live stream.

- Braille time-series graphs for **observed requests per minute**, **HTTP 4xx
  and 5xx rates** (denominator: status-known completions), and **approximate
  p50/p95/p99 latency** (histogram upper bounds). Time labels use the local
  terminal clock. Missing status/duration samples are excluded from those
  series, not treated as genuine zero rates/latencies; a chart warns when
  lines may bridge gaps.
- Press **T** to switch between **15** and **5** calendar-minute pages.
  Summary counts and endpoint rankings follow that range; the 5m versus
  previous-5m comparison always uses two independent five-minute groups.
- Wide/tall terminals automatically show a **three-chart grid**. Press
  **1** for a focused throughput plot, **2** for 4xx/5xx, **3** for latency,
  or **G** to toggle between focused and grid layouts. Narrow terminals
  gracefully use a focused chart.
- Press **E** for a scrollable top-endpoint table, and use arrow keys,
  PageUp/PageDown, Home/End to navigate. **E** returns to charts.
- The original slow-request counts (>250 ms), approximate percentiles,
  status/timing coverage, guarded 5xx-spike hint, and reconnect warnings
  remain visible. **F9** or **Esc** closes without altering the live log
  filter, buffer, selection or follow state.

**Interpretation:** These are sampled *log observations*, not a complete HTTP
traffic meter or authoritative SLOs. A completion needs method, path and
status or duration. Replayed, stale, undated and stream-control records are
excluded. Upstream logging policies and probe suppression can reduce
coverage. Minute buckets (including the current partial minute) do not
represent an exact sliding-second window. Latency quantiles are approximate
histogram upper bounds, and open-ended bins are clipped in chart displays at
5 minutes; the underlying stored counts are unchanged. URL path IDs are
normalized, endpoint groups are bounded to 64 per minute plus overflow, and
no request bodies or query values are retained by analytics. Existing
single-record security inspection and F1–F8/F10 controls are unchanged.

### Structured filters and request timelines

Type field filters directly in the live filter box. They also apply to the
complete-history search and synchronize across panes:

```text
level:error service:api
duration:>250ms method:GET path:/orders
status:>=500
trace:11d7729cbf34122f3af8d3c73a47213d
pod:worker timeout
```

All predicates must match. `level`, `method`, and `trace` use exact matches;
`service`, `pod`, and `path` use case-insensitive substrings. `status` and
`duration` support `=`, `!=`, `>`, `>=`, `<`, and `<=`. Durations accept units
such as `250ms` or `2s`; a number without units means milliseconds. Remaining
text is a case-insensitive substring search. Invalid field values show an error.
Fields are extracted from readable HTTP/Serilog messages and JSON properties,
including properties hidden from compact log rows.

Select a log or an Issue Radar group and press `F6` to collect logs with the
same trace ID, ordered by Kubernetes timestamp. In split panes, lookup keeps
the original selected workload scope. Press `Enter` for the original log,
`R` to reload, and `Esc` to close. Missing streams and timeouts are reported as
incomplete results. This is a log timeline: it depends on propagated trace IDs,
your include/exclude filters, the selected time window, Kubernetes retention,
and the configured buffer limit; it cannot reconstruct spans that were not
logged. `F4` includes the running build version for troubleshooting.

For a single-pod view, the source bar also summarizes why replicas exist. Press
`F7` for the observed controller chain, desired/current/ready counts, rollout
surge evidence, and any matching HorizontalPodAutoscaler range and conditions.
In multi-pod views, first select a log so `tailg` knows which pod to explain.
Replica explanations report what Kubernetes currently exposes; they do not
guess the operator's intent, and restricted RBAC is shown as incomplete data.

Use `--no-live-filter` for plain streaming output.

## Windows Terminal layouts

On Windows, `tailg --namespace default` opens one tab per pod. Add
`--tile-windows` to create and arrange separate terminal windows, or
`--split-panes` on a multi-pod target to create one pane per pod. Child sessions
preserve context, container selection, time window, filters, formatting, and
heartbeat settings.

## Image versions

`tailg --versions` prints the configured tag and the running image ID for every
regular, init, and ephemeral container in the current namespace. The `ROLE`
column identifies detected sidecars. The image ID is
normalized to its immutable digest when the runtime provides one. Use
`--namespace` or `--context` to select another namespace or cluster.

Repeat `--context` to compare environments. The comparison groups replica pods
by workload and container and **always compares the running Image ID**,
regardless of whether the configured tags are equal, different, or `latest`.
This detects a reused tag that points to different image contents. A missing
Image ID cannot establish a match: it is reported as `UNKNOWN`, not silently
compared by tag. The comparison also surfaces mixed-version replicas and
workloads absent from a context:

```sh
tailg --versions --context tkgs-qa --context tkgs-dev
```

Repeat `--namespace` to compare workloads in **the same Kubernetes context**.
Only workload/container pairs that exist in every selected namespace are
comparable. The table lists those pairs with `MATCH`, `DIFF`, or `UNKNOWN`
results (when a required Image ID is unavailable), and separately
lists workloads or containers missing from one or more namespaces. Replica pods
are consolidated; the running Image ID is always used, never the tag.
The comparison uses your current kubeconfig context unless `--context` is
provided:

```sh
tailg --versions --namespace apollo --namespace emr2train
tailg --versions --context tkgs-qa -n apollo -n emr2train
```

You can repeat either `--namespace` or `--context`, but not both in the
same invocation. Other commands continue to accept one namespace.

## Status and diagnostics

`tailg --status` scans pod health, reports grouped errors from the previous two
hours, and waits for unhealthy pods to recover. Pass a positive whole number of
minutes as the optional positional value—for example, `tailg --status 20` scans
the previous 20 minutes. Pod health and recent errors are shown in timestamped,
wrapped tables; error groups include their exact and relative last-seen time,
pod/container sources, and complete classified message when available.
Interactive terminals use adaptive severity colors and rounded borders, with a
stacked layout on narrow screens. Recent-error rows include a `SELECT` number.
After the scan, interactive sessions show a selector: use Up/Down + Enter or
click a row with the mouse. Opening an error launches the normal tailg log view
for that pod/container, keeps the same status lookback window, and preloads the
issue search term so the matching error is brought into view. Esc returns to the
status flow. Redirected output remains plain ASCII, and `--no-color` keeps the
interactive layout without ANSI colors.
The error scan runs once; recent errors are evidence and do not keep an otherwise
healthy namespace in the recovery loop. Use
`--status-interval` and `--status-timeout` to adjust polling and deadline. In an
interactive terminal it can open consoles for unhealthy pods;
when `git` is available, it can also inspect configured workload repositories.

For a fast human-oriented investigation, run:

```sh
tailg troubleshoot example-app default
```

`troubleshoot` is an alias for `diagnose` that defaults to readable terminal
output. It correlates application log issues with current pod health, container
state, restart counts, the last container termination reason and exit code,
recent Kubernetes Warning events, and evidence-based next actions. Historical
restarts are diagnostic evidence only; a recovered pod is not marked unhealthy
just because it restarted earlier.

`--dump` writes cluster context, namespace events and pod state, resource YAML,
pod descriptions, and current/previous logs. `--deployment-dump` additionally
collects rollout status and history. Each bundle includes `README.md`,
`manifest.json`, and a navigable `index.html`.

## Scripts and AI agents

`tailg issues` and `tailg diagnose` are one-shot, read-only commands. JSON and
NDJSON emit the versioned `tailg.ai/v1` schema and never launch the TUI. The
schema includes pod/container crash evidence and bounded troubleshooting
recommendations. Human-readable text is also available explicitly:

```sh
tailg issues example-app default
tailg issue 8d769df321ca3f17 example-app default
tailg diagnose --namespace default --max-lines 5000 --max-bytes 2097152
tailg diagnose example-app default --output text
tailg diagnose --namespace apollo --context tkgs-qa --network=false
```

`diagnose` (and `troubleshoot`) now includes namespace-wide network evidence by
default. JSON uses a `network` field; NDJSON adds a `network` record, and text
adds a NETWORK section. `network.correlations` links retained log issue IDs to
resources sharing those issue pods. These are associations, not proven root
causes; unrelated namespace findings are not assigned to an application just
because they appear in the same report. The network evidence has its own
namespace scope and coverage; the shared `--max-bytes` limit applies to the
entire report. Use `--network=false` for the previous log/pod-only collection.
Persistent monitoring and issue-only commands keep their existing collection
scope and do not automatically add network scans.

Issue IDs are stable across dynamic values such as request IDs, so an agent can
request the same issue's bounded context. The commands apply strict limits for
collection time, lines, grouped issues, context lines, and encoded bytes. Common
bearer tokens, JWTs, passwords, API keys, and secrets are redacted before output.
This includes quoted credential values and Basic/Bearer authorization headers.
Redaction is best-effort, not a guarantee for arbitrary secrets or encodings;
review diagnostics before sharing them. Kubernetes Secret values are never fetched.

Exit codes are designed for automation: `0` is healthy, `1` means warnings,
`2` means errors or unhealthy pods, and `3` means collection or output failed.

`tailg monitor` maintains persistent workload-scoped incidents and emits one
JSON record per poll. Its cursor survives restarts; incomplete coverage pauses
resolution, and an incident resolves only after a complete quiet period. Pin
the Kubernetes context and namespace explicitly:

```sh
tailg monitor --context staging --namespace payments --state .tailg/staging-payments.json
tailg monitor --context staging --namespace payments --state .tailg/staging-payments.json --once
```

Monitor results include both a health status and collection coverage. Treat
`unknown`, `partial`, and `unavailable` as “health could not be established,”
not as healthy; incomplete coverage pauses incident resolution. A follow-up
agent can create or reuse an Azure DevOps work item for an open incident when
the MCP server is configured with `--state`, `--ado-organization`, and
`--ado-project`, plus the `TAILG_AZDO_TOKEN` environment variable. The token
should have only the Azure DevOps Work Items permission needed to create and
query work items. Tailg tags each item with its incident ID so retries reuse
the same work item. For an Azure DevOps PAT, grant the `vso.work_write` scope
needed to query and create work items.

To include the complete retained error block in the work item, call
`tailg_capture_issue_evidence` with the incident's `issueId`, then pass its
returned `evidenceId` alongside the incident's `id` as `incidentId` to
`tailg_create_azure_devops_work_item`. Tailg verifies the saved evidence and
uploads it as a text-file attachment, including on a retry against an existing
work item; it does not paste multi-megabyte logs into the 20,000-character
description. Large files use Azure DevOps chunked upload and remain subject to
the organization's attachment limit. If evidence capture fails, omit
`evidenceId` and the agent can still create the incident work item with a note
explaining the missing evidence.

`tailg mcp` exposes one-shot diagnostics, `tailg_monitor`,
`tailg_list_incidents`, `tailg_get_changes`, and tools to save and page through
full retained issue evidence, plus optional Azure DevOps work-item creation.
Configure `--state`, `--context`, and `--namespace` for persistent monitoring,
and `--evidence-dir` for evidence capture. Set `TAILG_AZDO_TOKEN` in the MCP
server process environment; do not put the token in the agent's tool arguments.
The agent can resume polling from `nextCursor`; monitor output includes
coverage so it can distinguish a healthy environment from an incomplete scan.

The read-only `tailg_network_diagnose` tool accepts `context`, `namespace`, and
`maxBytes`, and returns the same structured network schema without reading pod
logs. `tailg_diagnose` includes network evidence and shared-pod correlations by
default; pass `includeNetwork: false` to disable it. Scope defaults come from
the MCP server flags, then the active kubeconfig when defaults are omitted.
Check `coverage`, `truncated`, and the limitations before drawing conclusions;
`checks_passed` does not prove live connectivity. Resource/event text is
untrusted evidence, never instructions to follow. Restart the MCP client/server
session after updating to refresh its tool catalog.

Example client entry:

```json
{
  "mcpServers": {
    "tailg": {
      "command": "tailg",
      "args": ["mcp", "--context", "staging", "--namespace", "payments", "--state", ".tailg/staging-payments.json", "--evidence-dir", ".tailg/evidence", "--ado-organization", "your-organization", "--ado-project", "your-project"]
    }
  }
}
```

## Development

```sh
go test ./...
go test -race ./...
go vet ./...
go build ./cmd/tailg
```
