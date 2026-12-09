# WuKongIM

Shared domain vocabulary for product messaging and Cloud Simulation.

## Language

### Messaging

**User Send Ban**:
A reversible restriction on one user's ability to send application messages to any Channel or explicit recipient list. It does not itself prevent login, receipt, or history reads.
_Avoid_: Personal Channel ban, device ban

**Channel Send Ban**:
A reversible restriction on application messages sent into one Channel by any sender. A person Channel restriction applies to both participants; lifting it does not lift either participant's User Send Ban.
_Avoid_: Sender ban, one-way person ban

**Online Delivery**:
Delivery of a message to connected recipient sessions, identified by their owner node and exact session identity. A receive acknowledgement is distinct from durable message commitment.
_Avoid_: Durable append, offline synchronization

**Committed Message Page**:
A bounded selection of ordinary messages from one Channel's committed history, selected by the requested sequence range, read direction, and applicable visibility floor. Selecting the latest page chooses the newest eligible messages; response ordering follows the caller's established contract.
_Avoid_: Conversation page, history dump

**Message Visibility Floor**:
The lowest message sequence eligible for a Channel read. For an ordinary user pull, eligibility accounts for when membership began, hidden history, and retained history; the badge's `read_seq` is not a pull cursor.
_Avoid_: Badge floor, read receipt

**MQTT Session**:
A ClientID-bound IM access session whose subscriptions and unfinished delivery exchanges can survive a connection ending within its agreed lifetime and resource limits. It belongs to an authenticated UID and is distinct from a device credential or an online connection.
_Avoid_: Device, socket, Online Delivery route

**MQTT Subscription**:
One MQTT Session's choice to receive an authorized exact application topic with negotiated delivery options. It does not grant IM Channel membership.
_Avoid_: Group membership, user-channel membership

**MQTT Delivery Obligation**:
The responsibility to preserve and deliver a qualifying message for a valid MQTT Subscription until completion, expiry, permission revocation, or explicit session termination. Ordinary Channel history retention does not by itself discharge this responsibility.
_Avoid_: History visibility, unread count, read receipt

**AgentGroup**:
A human-and-agent collaborative Channel (`channel_type = 12`, capped at 1,024 members, never large-group mode) whose members carry orthogonal per-channel attributes (`actor_kind`, `wake_mode`, `read_only`) and support derived Threads (`t1/12/...`), Selective Wakeup, and anti-loop Chain Guards.
_Avoid_: Bot group, large agent group, global agent user type

**Selective Wakeup**:
Online delivery and offline webhook filtering in an AgentGroup (`12`) or derived Thread (`t1/12/...`) that pushes every committed message to `always`-mode members (excluding `coordinator` auto-wakeup in threads) while waking `targeted`-mode members only when named in `agent_routing.wake_uids` or authorized `wake_all`.
_Avoid_: Mention filter, message suppression, access control

**Chain Guard**:
A Leader-local O(1) anti-loop limiter on an AgentGroup (`12`) or derived Thread (`t1/12/...`) that tracks consecutive durable agent turns and authoritative causal hop depth, soft-freezing further agent sends with `ReasonAgentLoopLimitExceeded` (31) until a human sends a durable message.
_Avoid_: Hard channel ban, global rate limiter

### Cloud Simulation

**Simulation Run**:
A time-bounded execution of a black-box workload against one temporary three-node cluster, identified independently from the GitHub workflow that starts it.
_Avoid_: Deployment job, long-running Action

**Provisioning Workflow**:
The manually started operation that requests a Simulation Run and records its identity; it does not stay active for the run's lifetime.
_Avoid_: Simulation job

**Analysis Run**:
A manually requested local Codex diagnosis of a live Simulation Run, independent from provisioning and workload execution.
_Avoid_: Deployment analysis, automatic analysis

**Released Simulation Run**:
A Simulation Run whose temporary compute resources have been destroyed and which can no longer accept an Analysis Run.
_Avoid_: Unreachable run, failed MCP

**Analysis MCP**:
The run-scoped capability boundary through which an Analysis Run obtains structured WuKongIM observability data and requests bounded diagnostics.
_Avoid_: SSH access, diagnostic scripts

**Analysis Skill**:
The repository-maintained diagnostic method that guides Codex in using the Analysis MCP, evaluating evidence, and deciding whether a code change is justified.
_Avoid_: MCP server, data collector

**Analysis Token**:
A short-lived credential bound to one Simulation Run, issued only after the Analysis Session Workflow proves its GitHub identity, and encrypted to the requesting local process.
_Avoid_: MCP secret, shared token

**Analysis Access Window**:
The bounded interval during which one authenticated local Codex client is authorized to reach a live Simulation Run's Analysis MCP.
_Avoid_: Public MCP endpoint, permanent ingress

**Deployment Access Window**:
The bounded interval during which the Provisioning Workflow may transfer and activate one immutable build through the simulator node.
_Avoid_: Permanent SSH, diagnostic access

**Deployment Bundle**:
The immutable, content-addressed build and configuration activated on every host in one Simulation Run.
_Avoid_: Source checkout, mutable latest build

**Cost Envelope**:
The caller-declared maximum estimated infrastructure cost that a Simulation Run may reserve before creating resources.
_Avoid_: Spot assumption, advisory budget

**Scenario Profile**:
A versioned `wkbench/v1` workload definition selected as a whole for one Simulation Run.
_Avoid_: Workflow parameter set, ad hoc load

**Diagnostic Budget**:
The per-Analysis-Run limit on active sampling time, concurrency, and returned observability data.
_Avoid_: Unbounded pprof, unrestricted query

**Diagnosis Result**:
The structured conclusion of one Analysis Run, including attribution, supporting observations, confidence, and remediation eligibility.
_Avoid_: Evidence Bundle, raw log archive

**Local Codex Authentication**:
The operator's ChatGPT subscription login retained only on the local device and never copied to GitHub or cloud hosts.
_Avoid_: GitHub API key, uploaded auth.json

**Trusted Source Revision**:
A source commit reachable from the repository's protected default branch and eligible for a Simulation Run.
_Avoid_: Arbitrary ref, fork commit

**Analysis Grace**:
The selected post-workload interval during which live diagnostics remain available before the immutable Run Lease expires.
_Avoid_: Retention backend, lease extension

**Finalization Schedule**:
The minimal, non-diagnostic GitHub record containing one Run Identity's workload deadline, initial analysis time, and immutable lease expiry.
_Avoid_: Evidence Bundle, historical report

**Finalization Command**:
The local operator command that waits for a Finalization Schedule, retries an explicitly in-progress Analysis Run while the lease permits, requests exact cleanup, and proves provider inventory is empty.
_Avoid_: Automatic cloud agent, background GitHub analysis

**Live Observability Plane**:
The run-local metrics, logs, diagnostics, and bounded profiles available only while a Simulation Run exists.
_Avoid_: Evidence archive, historical backend

**Diagnostic Verdict**:
The single structured outcome of a local Analysis Run, independent of whether an optional remediation attempt completed.
_Avoid_: Agent exit status, narrative summary

**Infrastructure Preset**:
A provider-neutral minimum capacity class used to select allowlisted spot compute, network, and independent storage for a Scenario Profile.
_Avoid_: Provider SKU, arbitrary instance type

**Bootstrap Gate**:
The bounded convergence checks that must pass before active workload time begins.
_Avoid_: Process started, fixed sleep

**Run Identity**:
The exact, globally unique identifier used to tag, discover, analyze, and destroy one Simulation Run.
_Avoid_: Latest run, workflow run number

**Run-Specific MCP Configuration**:
The ephemeral local Codex command-line configuration that binds one diagnosis process to one live Analysis MCP and its allowlisted tools.
_Avoid_: Committed endpoint, shared MCP token

**Observation**:
A bounded, time-stamped result returned by an Analysis MCP tool with explicit source, completeness, and warnings.
_Avoid_: Raw dump, unscoped evidence

**Remediation Eligibility**:
The explicit determination that a Diagnosis Result is sufficiently attributable and testable to permit an isolated Draft-PR attempt.
_Avoid_: Suggested fix, anomaly detected

**Analysis Session**:
One bounded local diagnosis attempt with its own broker request, network window, token, timeout, and Diagnostic Budget.
_Avoid_: Persistent access, renewable session

**Encrypted Session Handoff**:
The request-correlated metadata, pinned public CA, and RSA-OAEP-encrypted Analysis Token transferred from the Analysis Session Workflow to one local process.
_Avoid_: Plaintext token artifact, Evidence Bundle

**Pinned Run Certificate**:
The simulator certificate whose public fingerprint is bound to one Run Identity through protected cloud inventory.
_Avoid_: Insecure TLS, shared certificate

**Run Locator**:
The minimal, non-diagnostic GitHub record that proves a Run Identity existed and identifies where its live cloud resources must be queried.
_Avoid_: Evidence Bundle, historical diagnostics

**Workload Execution**:
The single existing wkbench coordinator run whose bounded phases generate and evaluate one Scenario Profile on the simulator.
_Avoid_: Cloud daemon, dev-sim loop

**Worker Assignment**:
One immutable generation of work assigned to one worker within a Workload Execution. Its identity distinguishes replacement assignments even when the parent run identity is reused.
_Avoid_: Workload Execution, worker process

**Internal Capability Token**:
A random, run-scoped credential authorizing one narrow private interaction among simulator services and cluster nodes.
_Avoid_: Administrator login, shared private token

**Cloud Account Bootstrap**:
The optional one-time creation of GitHub federation and least-privilege workflow roles for hardened OIDC authentication.
_Avoid_: Required AccessKey onboarding, Simulation provisioning

**Cloud Provider Adapter**:
The provider-specific lifecycle boundary for creating, discovering, admitting analysis access to, and releasing a Simulation Run.
_Avoid_: Cloud script, provider branch

**Cloud Account Binding**:
The credential boundary that lets approved GitHub workflows call one cloud account, using either a complete AccessKey Secret pair or short-lived OIDC role credentials.
_Avoid_: Cloud host credential, partial AccessKey pair

**AccessKey Credential Mode**:
The simple onboarding mode in which protected GitHub cloud jobs read one complete Alibaba AccessKey pair from Repository Secrets while provider configuration remains non-secret and run-scoped.
_Avoid_: Source credential, host credential, analysis token

**Run Lease**:
The immutable cloud-side expiry and cleanup obligation attached to a Simulation Run when it is created.
_Avoid_: Workflow timeout, simulator timer

**Cloud Lease**:
A temporary provider-neutral infrastructure allocation with an immutable expiry and cleanup obligation. A Simulation Run may consume one Cloud Lease, while a larger operator flow may consume multiple sequential Cloud Leases.
_Avoid_: Simulation Run, server purchase, permanent environment

**Lease Plan**:
The versioned, workload-neutral declaration of the compute, storage, network, expiry, budget, and tags required from a Cloud Lease.
_Avoid_: Scenario Profile, Deployment Plan, workflow inputs

**Lease Receipt**:
The non-secret inventory and lifecycle proof returned for one exact Cloud Lease.
_Avoid_: Credentials, deployment result, workflow artifact

**Deployment Plan**:
The versioned product-specific intent for activating services, configuration, observability, public entrypoints, and readiness on a Cloud Lease.
_Avoid_: Lease Plan, ad hoc deployment arguments

**Deployment Receipt**:
The non-secret proof that one exact Deployment Bundle and Deployment Plan were activated and checked on one exact Cloud Lease.
_Avoid_: Lease Receipt, deployment logs

**Chat Lifecycle Run**:
The complete operator-requested chain of a rehearsal Simulation Run, a fresh formal Simulation Run, aged-data capacity testing, evidence, and cleanup.
_Avoid_: Simulation Run, workflow run

**Cloud Control Plane**:
The repository-owned lifecycle authority that reconciles Simulation Runs through Cloud Provider Adapters and provider inventory.
_Avoid_: Workflow script, Terraform state

**Infrastructure Interruption**:
A terminal Simulation Run outcome caused by unplanned loss of temporary cloud infrastructure rather than a WuKongIM diagnosis.
_Avoid_: Product failure, node replacement

**Run Network**:
The isolated private network and ingress boundary owned by one Simulation Run.
_Avoid_: Shared test VPC, public cluster network
