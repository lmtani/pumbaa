# Debug View

Inspect workflow execution tree and call-level details.

<div class="grid cards" markdown>

-   :material-file-tree: **Execution Tree**

    Navigate workflow structure with expandable nodes

-   :material-clipboard-text: **Call Details**

    View inputs, outputs, commands, and logs

-   :material-chart-timeline: **Timeline Analysis**

    Visualize task durations and identify bottlenecks

-   :material-chart-box: **Resource Efficiency**

    Analyze CPU, memory, and disk utilization

</div>

!!! note "Requirement"
    Requires a working connection to your Cromwell server (set via `--host` or `CROMWELL_HOST`).

## :material-rocket-launch: Quick Start

=== "From Dashboard"

    Press ++enter++ on any workflow

=== "CLI"

    ```bash
    pumbaa workflow debug --id <workflow-id>
    ```

    Other options: `--file metadata.json` to debug from a saved metadata file (offline), and `--expand-subworkflows` to fetch subworkflow metadata upfront.

## :material-keyboard: Navigation

| Key | Action |
|:---:|--------|
| ++up++ / ++down++ | Navigate tree |
| ++right++ / ++left++ | Expand / Collapse |
| ++enter++ | Toggle expand |
| ++tab++ | Switch panel focus |
| ++shift+e++ | Expand all nodes |
| ++shift+c++ | Collapse all nodes |
| ++slash++ | Search tree · ++n++ / ++shift+n++ next/prev match |
| ++f++ | Expand failed/preempted paths |
| ++"]"++ / ++"["++ | Jump to next / previous failure |
| ++u++ | Jump to what the selected task waited for (walks the critical path) |
| ++shift+f++ | Failure summary (grouped by error) |
| ++e++ | Error details for selected node |
| ++d++ | Node details panel |
| ++"$"++ | Cost breakdown by task |
| ++w++ | Watch mode (auto-refresh) |
| ++y++ | Copy menu (context-sensitive) |
| ++"<"++ / ++">"++ | Resize tree/details split |
| ++a++ | Chat with AI |
| ++o++ | Open the run that produced a cache hit |
| ++shift+o++ | Cache lineage: pick any run in the chain |
| ++esc++ | Close modal / back · ++ctrl+c++ quits |

## :material-lightning-bolt: Quick Actions

Quick actions are context-sensitive and depend on the selected node type. Press number keys ++1++ to ++6++ to trigger actions.

### Workflow / SubWorkflow Nodes

| Key | Action | Description |
|:---:|--------|-------------|
| ++1++ | **Inputs** | The inputs file as submitted; on a subworkflow, the inputs its call received |
| ++2++ | **Outputs** | Workflow outputs; on a subworkflow, the outputs of its call |
| ++3++ | **Options** | Submitted workflow options (a subworkflow runs with the root's) |
| ++4++ | **Timeline** | Open the timeline modal (Gantt of tasks and subworkflows) |
| ++5++ | **Workflow Log** | Load and display workflow log |

### Task / Shard Nodes

| Key | Action | Description |
|:---:|--------|-------------|
| ++1++ | **Inputs** | Open modal with task inputs |
| ++2++ | **Outputs** | Open modal with task outputs |
| ++3++ | **Command** | View executed command |
| ++4++ | **Logs** | Switch to logs view (stdout/stderr/monitoring) |
| ++5++ | **Efficiency** | Analyze resource usage (requires monitoring script) |
| ++6++ | **AI Chat** | Open chat with selected context data |
| ++o++ | **Producing Run** | Open the run that actually executed this cache hit (only on cache hits) |
| ++shift+o++ | **Lineage** | List every run in the cache chain and open any of them |

!!! tip "Copy to Clipboard"
    In modals, press ++y++ to copy content to clipboard.

## :material-robot: AI Chat Integration

Press ++6++ or ++a++ on a **Task** or **Shard** node to open the AI chat with task context.

### Context Selection

Before starting the chat, you'll be prompted to select which data to include in the AI context:

| Option | Description |
|--------|-------------|
| **Metadata** | Task info, status, timing, command |
| **Stderr** | Standard error output (last 200 lines) |
| **Stdout** | Standard output (last 200 lines) |
| **Monitoring** | Resource efficiency analysis |
| **Batch Logs** | Google Batch logs (requires Google Batch backend) |

!!! tip "Debugging Failed Tasks"
    When debugging a failed task, select **Metadata** + **Stderr** for the most relevant context. The AI can help interpret error messages and suggest fixes.

### Selection Controls

| Key | Action |
|:---:|--------|
| ++up++ / ++down++ | Navigate options |
| ++space++ | Toggle selection |
| ++enter++ | Confirm and start chat |
| ++esc++ | Cancel |

## :material-cached: Following Cache Hits

A task served from call caching did not run in this workflow: its outputs, logs and command belong to the run that produced them. And that run may itself have reused the results from an even earlier one, so the run a cache hit points at is often not where the work happened.

Cache-hit tasks are marked with ⇠ in the tree. Selecting one follows the whole chain in the background, and the details panel shows its lineage first, before the (copy-only) timing:

```
Cache
Status: Hit · produced 2 runs back (1 cached in between)
◆ this run    885aae9e  02 Oct 14:47  cache hit
⇠ 1 run back  5a61ca60  02 Oct 01:10  cache hit
✓ 2 runs back 6c4c6332  29 Sep 10:03  ran 6m23s
o open producing run  O choose a run
```

- ++o++ jumps straight to the **producing run** — the one that executed the task — with the cursor already on it, so ++1++–++5++ show the real inputs, outputs, command, logs and efficiency.
- ++shift+o++ opens the **lineage** modal to open any run of the chain, intermediate ones included.
- The header reads **Debug › Cache source**, and ++esc++ returns to the workflow you came from with the tree exactly as you left it.

If the chain cannot be followed to the end (a source whose metadata was deleted, an unreadable pointer), the lineage shows the runs it reached and why it stopped, and ++o++ opens the furthest one. Following cache hits needs a server connection.

## :material-timer-outline: Timeline Analysis

Press ++4++ on a **Workflow** or **SubWorkflow** node to open the timeline modal: a Gantt chart of the run, every bar drawn against the same clock.

- **Subworkflows are expanded**, however deep: each one is a group (`━` across its span) with its own calls indented under it
- **Scatters are one line** (`Task ×51`); the shards of a scattered subworkflow are merged, so a task run once per shard is a single `×N` line
- **Retried attempts** (preempted, or failed and run again) are drawn as `▒` and counted with `⟳N`; call-cache hits are marked `⇠`
- **Running tasks** are drawn up to now; a task with no recorded end in a run that is over (aborted, for one) stops where the run did
- The **time axis** stays at the top while you scroll, ticking on round times; midnight is labeled with the date, so a run crossing days reads unambiguously
- ++s++ switches between **execution order** (by start) and **longest first** (within each level)
- ++c++ highlights the **critical path** (see [Task Dependencies](#task-dependencies)) and dims everything else

Subworkflows not yet loaded in the tree are fetched in the background (one request for the expanded metadata, shared with the cost modal: whichever opens first fetches it, and the other reuses it until the next watch refresh). Offline (`--file`), the ones missing from the file are shown as *not loaded*: open the run with `--id`, or save its metadata with `expandSubWorkflows=true`.

!!! tip "Zooming in"
    The workflow's timeline puts every level on the whole run's clock. Navigate to a subworkflow node and press ++4++ to see its timeline on its own, its span filling the axis.

## :material-graph-outline: Task Dependencies

The tree shows how tasks depend on each other, inferred from the run itself: a task depends on another when one of its inputs is a file the other produced. No WDL is needed (the imported files are not in Cromwell's metadata anyway), and the links are exact — shard to shard, across subworkflow boundaries.

- **In the tree**, selecting a task marks its relatives: `↑` on what it read from, `↓` on what read from it. A collapsed scatter or subworkflow hiding some shows how many (`↓2`).
- **In the details panel**, *Dependencies* lists what the task waited on — the last one to end first, with how long the task took to start after it — and what it feeds. A long gap there is queueing or VM provisioning, not work.
- **On the workflow** (and on a loaded subworkflow), *Critical path* lists the chain of tasks that set when it ended: each one was waiting for the previous. Making anything off this path faster does not end the run sooner.
- ++u++ jumps to what the selected task waited for. On the workflow it jumps to the task that ended last, so pressing it again and again walks the critical path back from the end. Subworkflows on the way are loaded as needed.

The links are as fine as what is loaded: a subworkflow not loaded yet counts as one step, and loading it (or opening the timeline or the cost breakdown, which fetch everything) refines them. Two limits: values that are not files (a sample name, a number) are not followed, and a task that has not started yet has no recorded inputs.

## :material-currency-usd: Cost Breakdown

Press ++"$"++ to open the per-task cost breakdown modal.

- Tasks are listed with their **estimated cost**, sorted by the most expensive first
- Costs are billed on **VM lifetime** (provisioning to teardown), not just task wall-clock time
- **Subworkflow costs are included by default** — the modal fetches expanded metadata as needed

### Pumbaa's estimate, next to Cromwell's

Cromwell prices a VM by its cores and memory only, and only for the machine families it knows (N1, N2, N2D). A GPU is left out of its figure without a warning, and a task on any other family (`predefinedMachineType: g2-standard-8`, an E2, a C3...) gets no price at all, which makes the run's total come back as zero.

When a run has either, the modal shows a second column and a second total: **Pumbaa's estimate** at Google Cloud's list prices. **Pumbaa prices only GPUs and the machines Cromwell could not price.** Everywhere else the estimate is Cromwell's own figure, taken as it is and not checked, plus the GPUs it left out and the machines it could not price, read from the machine type itself (a `g2-standard-8` is billed for its 32 GB and its L4, whatever `memory` the task asked for). Under the estimate the modal splits it this way, and a task whose figure is Cromwell's own reads `same` in the Pumbaa column; only the rows with a number of their own were priced by pumbaa. A run Cromwell priced whole looks as it always did.

The header shows the estimate as `≈$`, next to Cromwell's total, without opening the modal: when Cromwell says it could not price some calls, the subworkflows are fetched in the background (the calls it gave up on are usually inside one) and priced. Until the estimate arrives, or when it cannot be had, Cromwell's total carries a `⚠`: it is known to be short (when Cromwell could not price a VM it answers a total of zero, shown as `$—`). The estimate carries a `⚠` too when it leaves part of the run out — a machine the price list could not price, or one Cromwell had no rate for and the task named no type — so a floor never reads as the run's cost; the modal lists what is missing and why. Two cases still wait for the modal to be opened: a run being watched (++w++), and a GPU attached to a machine Cromwell does price inside a subworkflow, which Cromwell reports no problem for.

The details of a task name the machine type and the GPUs it asked for, say whether the attempt ran on a spot or an on-demand VM, and show its cost by both readings: Cromwell's rate, or that it had none, and Pumbaa's hourly list price with the GPU's part of it.

- It is an **estimate at list prices**: no committed-use or negotiated discounts, and no disks (Cromwell's figure has none either, so the two stay comparable). The billing export is the authority.
- Cromwell's own figure is not checked. One known gap in it: a task that names no machine type runs on an N1 custom machine, which Google bills about 5% above the predefined N1 rates Cromwell prices it at; the estimate carries that difference over.
- Only a machine type the task names can be priced. When the task names none, Cromwell sizes a custom machine and does not record which; such a task Cromwell could not price stays in resource-hours (`~`).
- Prices are read with your Google credentials (the ones used for `gs://` files) and kept in `~/.pumbaa/pricing.db`: the price list is downloaded once, about ten seconds, and reused for 30 days; a machine type is looked up once. The modal says how old the prices are, and what it could not price and why. What could not be priced is looked up again each time the modal is opened, so logging in (`gcloud auth application-default login`) while pumbaa runs is enough.

!!! tip "Where is my money going?"
    Combine the cost modal with the timeline (++4++) and resource efficiency (++5++) views: the most expensive tasks are usually the best candidates for right-sizing.

## :material-alert-circle: Investigating Failures

For workflows with failed tasks:

1. Press ++f++ to expand only the failed/preempted paths of the tree
2. Jump between failures with ++"]"++ / ++"["++
3. Press ++shift+f++ for a **failure summary** modal that groups failures by error message
4. Press ++e++ on a node to see its full error details

For workflows still running, press ++w++ to enable **watch mode** — the tree refreshes automatically while preserving your expand/collapse state.

## :material-chart-areaspline: Resource Efficiency

Press ++5++ on a **Task** or **Shard** node to analyze resource utilization.

!!! warning "Requirement"
    This feature requires the **monitoring script** to be configured in Cromwell. See [Resource Monitoring](resource-monitoring.md).

**Displayed metrics:**

| Metric | Description |
|--------|-------------|
| **CPU** | Peak and average usage vs. allocated cores |
| **Memory** | Peak usage vs. allocated memory |
| **Disk** | Peak usage vs. allocated disk space |
| **Efficiency %** | Visual gauge showing utilization percentage |

!!! tip "Cost Optimization"
    Low efficiency indicates over-provisioned resources. Consider reducing CPU/memory/disk allocations for tasks with < 50% efficiency.

## :material-sync: Preemption Summary

For **Workflow** and **SubWorkflow** nodes running with preemptible instances, the details panel shows:

- **Cost Efficiency** — Overall efficiency considering preemption overhead
- **Preemptible/Total Tasks** — How many tasks used preemptible instances
- **Total Attempts** — Including retries after preemptions
- **Total Preemptions** — Number of times tasks were preempted

### Problematic Tasks

Tasks with high preemption impact are highlighted:

- Tasks with **< 70% cost efficiency**
- Tasks where preemption caused **> 10% cost overhead**

!!! info "Subworkflows"
    Preemption stats are calculated per-level. Navigate into subworkflows to see their individual preemption analysis.

## :material-chart-bar: Scatter/Shard Summary

For **Call** nodes with multiple shards (scatter operations), the panel shows:

- **Total Shards** count
- **Status Breakdown** — Done, Running, Failed, Preempted counts
- **Timing Statistics** — Wall clock, min/max/avg per-shard duration

Expand the node to navigate individual shards.

## :material-book-open-variant: See Also

- [:material-view-dashboard: Dashboard](dashboard.md)
- [:material-file-document: Metadata](metadata.md)
- [:material-monitor: Resource Monitoring](resource-monitoring.md)
