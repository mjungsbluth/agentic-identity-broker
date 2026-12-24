# Feature Specification: Cluster E2E Tests on kind

**Feature Branch**: `claude/sleepy-pasteur-0e3eua`

**Created**: 2026-12-24

**Status**: Draft

**Input**: User description: "Run kind-based E2E tests with GitHub Actions. Focus on the extra tests this gives that are not possible in the existing E2E tests: database migrations, rolling updates, Helm."

## Background

The existing suites leave the deployed system untested:

| Existing check | What it runs | What it cannot see |
|---|---|---|
| Backend, ExtProc, and frontend E2E (`tests/e2e/`) | One broker, in-process, normally on in-memory storage | Images, the chart, more than one replica, restarts, upgrades |
| Migration integration tests (`tests/integration/migrations/`) | Migration SQL against a PostgreSQL container, as the schema owner | The migrate image, the Helm hook, the grants step, the broker's restricted database role |
| Helm checks in CI | `helm lint` and assertions on `helm template` output | Whether the rendered release starts and serves |
| `scripts/validate-helm-chart.sh` | Install into kind, check `/health` | Not run in CI; no journeys, upgrades, or replicas; applies unpinned operator manifests |

This feature adds a **cluster suite**: acceptance tests that install the chart with the built images
into a local Kubernetes cluster and exercise the release from outside, the way an operator and a
client would. It covers only behavior that needs a real cluster. It does not repeat functional
coverage that the in-process suites already give.

Terms used in this spec:

- **Candidate**: the chart and images built from the commit under test.
- **Baseline**: the chart and images of the latest published release (see Assumptions for the fallback).
- **PR tier**: scenarios that run on pull requests. **Nightly tier**: scenarios that run on a schedule.
- **Probe traffic**: a steady stream of requests sent through the release's Service during a disruption.

## User Scenarios & Testing *(mandatory)*

Each acceptance scenario maps 1:1 to one `It()` block in `tests/e2e/kind/` (Constitution Principle
XIII). The suite needs a container runtime, so its first red run may happen in CI.

### User Story 1 - A fresh install serves as the chart promises (Priority: P1)

A contributor changes the chart, a Dockerfile, or startup code. Before merge, they learn whether a
fresh install of the candidate on PostgreSQL starts under the chart's default security settings,
accepts the configuration the chart renders, and keeps its two listeners separated.

**Why this priority**: Every other story builds on a working install. Today nothing in CI installs
the chart, so a broken image, a configuration key the binary rejects, or a volume mount that fails
on a read-only root file system reaches a release unnoticed.

**Independent Test**: Install the candidate into an empty cluster with PostgreSQL storage and run
the scenarios below. This alone replaces `scripts/validate-helm-chart.sh`.

**Acceptance Scenarios**:

1. **Given** an empty cluster with PostgreSQL available, **When** the candidate chart is installed
   with PostgreSQL storage and the chart's default security contexts, **Then** every pod becomes
   ready, no container runs as root or with a writable root file system, and `GET /health` through
   the end-user Service returns `200` with `status: healthy`.
2. **Given** the installed release, **When** an administrator creates a service, a permission set,
   and an agent through the admin Service, and a user then reads that agent through the end-user
   Service, **Then** the agent is returned, proving the release reads and writes PostgreSQL with the
   configuration the chart rendered.
3. **Given** the installed release, **When** a client calls an admin API path on the end-user
   Service port, **Then** the request is not served by the admin API (connection refused or `404`),
   and an end-user Ingress, when enabled, routes only to the end-user port.
4. **Given** a release configured with a trust anchor whose key set is a file projected from a
   Secret into the trust directory, **When** a token signed by that key is presented, **Then** it is
   accepted; **and When** the Secret is replaced with a different key and the kubelet has updated
   the volume, **Then** a token signed by the new key is accepted and one signed by the old key is
   rejected, without a pod restart.
5. **Given** a release configured with an OAuth2 client secret supplied as a mounted file,
   **When** the broker uses that credential in a third-party token request, **Then** the mock
   provider receives the secret from the file, proving credential files work on Secret volumes.
6. **Given** a release with the session sweep enabled and one stored session that expires inside
   the lookahead window, **When** a Job is created from the sweep CronJob, **Then** the Job
   completes successfully and the session's access token has been refreshed.
7. **Given** the installed release, **When** it is uninstalled, **Then** no workload, Service,
   ConfigMap, or Secret created by the chart remains.

---

### User Story 2 - Migrations work the way the chart runs them (Priority: P1)

A contributor adds or changes a migration, the migrate image, or the grants script. Before merge,
they learn whether the chart's migration hook applies the full schema in order, whether the broker
then works under its restricted database role, and whether a failing migration is contained.

**Why this priority**: Migration tests today run the SQL as the schema owner. In a deployment the
SQL is run by the migrate image inside a pre-install/pre-upgrade hook, and the broker connects as a
separate role that holds only the privileges the grants step gives. A defect in any of those links
causes an outage on the next release.

**Independent Test**: Install the candidate against an empty database with separate migration and
broker roles and inspect the result; then attempt an upgrade whose migration fails.

**Acceptance Scenarios**:

1. **Given** an empty database with a migration role and a separate broker role, **When** the
   candidate is installed, **Then** the schema is created, the grants are applied, and only then do
   broker pods start; the recorded schema version equals the highest migration in the repository and
   is not marked dirty.
2. **Given** the installed release, **When** the journey from Story 1 scenario 2 and a third-party
   session journey (authorize, callback, stored session, refresh) run, **Then** all succeed while
   the broker role owns no table and holds no schema-changing privilege, proving the granted
   privileges are sufficient for runtime behavior.
3. **Given** the installed release, **When** the broker role attempts a schema change, **Then**
   PostgreSQL rejects it, proving the suite really runs the broker under the restricted role.
4. **Given** a database at the schema version before migration `037`, **When** the migration hook
   runs, **Then** migration `037` (the only non-transactional migration, permitted by
   `adrs/039-concurrent-session-expiry-index.md`) applies through the migrate image and leaves the
   schema clean.
5. **Given** a healthy release serving probe traffic, **When** an upgrade is attempted whose
   migration fails, **Then** the upgrade reports failure, the pods from before the upgrade keep
   serving with no failed probe request, and no pod of the new version is started.
6. **Given** a release whose migration has already been applied, **When** the same chart is
   upgraded again without changes, **Then** the migration hook succeeds as a no-op and the release
   stays healthy.

---

### User Story 3 - An upgrade from the last release loses no data and no requests (Priority: P2)

A maintainer prepares a release. Before merge of each change, they learn whether an operator who
runs the previous release can upgrade to the candidate with data intact, without failed requests,
and with a working way back.

**Why this priority**: The chart migrates the schema before it replaces pods, so pods of the
previous release run against the new schema during every rollout. No existing test runs two
versions at once. This story also checks graceful termination, which the chart does not yet
configure explicitly.

**Independent Test**: Install the baseline with two replicas, seed data, start probe traffic,
upgrade to the candidate, and compare.

**Acceptance Scenarios**:

1. **Given** the baseline release with seeded data (an agent, a service, a permission set, a user
   grant, a stored third-party session, and a decided approval), **When** it is upgraded to the
   candidate, **Then** every seeded record is readable through the candidate's APIs with unchanged
   identifiers and values, and the stored session still yields a usable access token.
2. **Given** the baseline release with two replicas and the schema already migrated to the
   candidate's version, **When** the baseline pods serve the read and write journeys from Story 1
   scenario 2, **Then** they succeed, proving the previous release tolerates the new schema for the
   duration of a rollout.
3. **Given** the baseline release with two replicas and probe traffic at a steady rate, **When** it
   is upgraded to the candidate, **Then** the rollout completes and no probe request fails or
   receives a `5xx` response.
4. **Given** an OAuth2 authorization flow that reached the consent step on a baseline pod, **When**
   the rollout replaces all pods before the user approves, **Then** the user completes consent and
   the agent exchanges the code for a token on candidate pods.
5. **Given** a broker token issued before the upgrade, **When** it is verified against the key set
   published after the upgrade, **Then** verification succeeds, and the token is still accepted by
   the candidate for token exchange.
6. **Given** a healthy candidate release, **When** only a broker configuration value changes in an
   upgrade, **Then** the pods are replaced and the new value is in effect.
7. **Given** a release upgraded from baseline to candidate with a configuration-only difference,
   **When** `helm rollback` is run, **Then** the previous revision is serving again with the earlier
   configuration and the seeded data is still readable.

---

### User Story 4 - Several replicas behave as one broker (Priority: P3)

A maintainer wants evidence, every night, that behavior which depends on shared state is correct
when requests for one flow land on different pods.

**Why this priority**: The in-process suites start one broker. Cross-replica defects (a missed
notification, per-pod state, a race at first start) are invisible there. They are less likely to be
introduced by a single pull request, so a nightly run is enough.

**Independent Test**: Install the candidate with at least two replicas and address individual pods
directly for each half of a flow.

**Acceptance Scenarios**:

1. **Given** a gateway long-polling approval state on pod A, **When** the user approves the pending
   tool call through pod B, **Then** the long-poll on pod A returns the approved state within the
   configured coalesce window plus two seconds, not at its timeout.
2. **Given** an OAuth2 authorization request handled by pod A, **When** consent, the redirect back
   to authorize, and the token request are each sent to pod B, **Then** the flow completes and a
   token is issued.
3. **Given** a third-party authorization started on pod A, **When** the provider callback arrives
   on pod B, **Then** the session is stored and visible through both pods.
4. **Given** a client assertion accepted by pod A, **When** the same assertion is presented to
   pod B, **Then** pod B rejects it as replayed.
5. **Given** one session inside the refresh window and a mock provider that counts refresh calls,
   **When** the sweep is invoked on every replica at the same time, **Then** the provider receives
   exactly one refresh request for that session and the stored tokens are the ones from that
   response.
6. **Given** an empty database and local OAuth2 server mode, **When** three replicas start at the
   same time, **Then** all become ready, exactly one current signing key exists, and every pod
   publishes the same key set.

---

### User Story 5 - The release survives infrastructure disruption (Priority: P3)

A maintainer wants evidence, every night, that the release recovers on its own from the
disruptions a cluster routinely causes.

**Why this priority**: These failures are rare per pull request and slow to provoke, but they are
the ones operators meet in production and no existing suite can provoke them.

**Independent Test**: With a healthy multi-replica release, restart PostgreSQL, drain a node, and
install with the operator-managed database, each as a separate scenario.

**Acceptance Scenarios**:

1. **Given** a healthy release, **When** PostgreSQL is restarted and becomes available again,
   **Then** data requests succeed again within 60 seconds without any broker pod restart.
2. **Given** a gateway long-polling approval state before a PostgreSQL restart, **When** PostgreSQL
   is available again and a user approves a pending tool call, **Then** a new long-poll returns the
   approved state within the coalesce window plus two seconds, proving the notification channel
   reconnected.
3. **Given** PostgreSQL is unavailable, **When** a client calls a data-backed API, **Then** the
   broker answers with an error response and stays running; no pod enters a crash loop.
4. **Given** a release with two replicas on a two-node cluster and a PodDisruptionBudget enabled,
   **When** one node is drained under probe traffic, **Then** at least one pod stays ready
   throughout and no probe request fails.
5. **Given** a cluster with the Zalando PostgreSQL operator at a pinned version, **When** the
   candidate is installed in operator mode, **Then** the database is provisioned, migrations and
   grants complete, and Story 1 scenario 2 passes.

### Edge Cases

- No published baseline exists (for example in a fork without releases): the upgrade scenarios use
  the fallback baseline from Assumptions and say so in the report; they are not silently skipped.
- The candidate introduces a breaking change that deliberately ends compatibility with the
  baseline: the suite has one documented, reviewable way to mark the affected upgrade scenario as
  an expected break for that pull request; the default is fail.
- The kubelet updates a projected Secret volume with a delay: the rotation scenario waits for the
  new content with a bound and fails with a message that names the stale file, not a generic timeout.
- A scenario fails midway: later scenarios in the same run start from a clean namespace and
  database, so one failure does not cascade.
- An image pull from an external registry fails or is rate-limited: the run fails in setup with a
  message that names the image, distinct from a scenario failure.
- Probe traffic fails because the test's own connection path broke (for example a port-forward
  that dies with the pod it targets): probe traffic must go through a path that survives pod
  replacement, so that a test artifact is never reported as broker downtime.
- A pull request touches none of the paths that affect the deployed system: the PR tier does not
  run, and the required merge gate still passes.

## Concrete Example Journeys *(mandatory)*

All names, keys, and tokens below are synthetic. The cluster is named `aib-e2e`; the release is
`broker` in namespace `broker`; the Service is `broker-agentic-identity-broker` with end-user port
`8000` and admin port `14000`.

### Journey 1 — Dana's pull request adds a migration and the install is checked (User Story 1, Scenarios 1–2; User Story 2, Scenarios 1–3)

**Cast**: Dana, a contributor. Her pull request adds migration `049_add_example_table`. Database
`broker` on host `postgres.broker.svc.cluster.local`, with role `broker_migrate` (schema owner) and
role `broker_app` (runtime). Administrator principal `admin@example.com`; user `alice@example.com`.

**Step 1 — Dana pushes; the PR tier starts because `migrations/` changed**

The workflow builds the candidate broker and migrate images, creates the cluster, loads the images,
and deploys PostgreSQL with the two roles and their Secrets `broker-db-migration` and `broker-db`.

**Step 2 — The suite installs the candidate with these values (excerpt)**

```yaml
replicaCount: 2
storage:
  type: postgres                     # enables the migration hook and PostgreSQL storage
postgresql:
  external:
    enabled: true
    host: postgres.broker.svc.cluster.local
    database: broker
    migrationSecretName: broker-db-migration   # broker_migrate: runs the schema migrations
    brokerSecretName: broker-db                # broker_app: the only role the broker pods use
migration:
  enabled: true
  grants:
    enabled: true                    # grants run after migrations, before broker pods start
broker:
  server:
    enduser:
      authentication:
        preauth:
          principalHeaderName: X-Remote-User
    admin:
      authentication:
        preauth:
          principalHeaderName: X-Remote-User
```

**Step 3 — The suite observes the order of events**

| Order | Observed event | Checked by |
|---|---|---|
| 1 | Migration Job starts; `migrate` container exits `0` | Story 2, scenario 1 |
| 2 | `apply-grants` container exits `0` | Story 2, scenario 1 |
| 3 | Broker pods are created and become ready | Story 1, scenario 1 |

The recorded schema version is `49`, not dirty.

**Step 4 — Health through the end-user Service**

```http
GET /health HTTP/1.1
Host: broker-agentic-identity-broker.broker.svc:8000

HTTP/1.1 200 OK
Content-Type: application/json

{
  "status": "healthy",
  "timestamp": "2026-12-24T10:15:00Z",
  "uptime_seconds": 12
}
```

**Step 5 — The administrator creates an agent; Alice reads it**

```http
POST /api/agents HTTP/1.1
Host: broker-agentic-identity-broker.broker.svc:14000
X-Remote-User: admin@example.com
Content-Type: application/json

{ "display_name": "Data Analysis Assistant", ... }

HTTP/1.1 201 Created
Content-Type: application/json

{ "id": "550e8400-e29b-41d4-a716-446655440000", "display_name": "Data Analysis Assistant", ... }
```

```http
GET /api/consent/agents/550e8400-e29b-41d4-a716-446655440000 HTTP/1.1
Host: broker-agentic-identity-broker.broker.svc:8000
X-Remote-User: alice@example.com

HTTP/1.1 200 OK
Content-Type: application/json

{ "id": "550e8400-e29b-41d4-a716-446655440000", "display_name": "Data Analysis Assistant", ... }
```

**Step 6 — The suite proves the runtime role is restricted**

Connected as `broker_app`, the statement `CREATE TABLE probe (id int)` is rejected by PostgreSQL
with a permission error.

**Observable result**: The pull request shows the check "Cluster E2E (PR tier)" as passed. Had
Dana's migration needed a privilege the grants step does not give, step 5 would have failed with
the broker's error response and the pod logs would be attached to the run.

### Journey 2 — Upgrading from the last release under traffic (User Story 3, Scenarios 1, 3, 5)

**Cast**: Baseline release `0.9.0`; candidate built from the pull request. Two replicas. Seeded
agent `550e8400-e29b-41d4-a716-446655440000`. Probe traffic: 20 requests per second to
`GET /health` and 2 per second to `GET /api/consent/agents` as `alice@example.com`.

**Step 1 — 10:20:00: the suite installs the baseline and seeds data**

Chart `oci://ghcr.io/<owner>/agentic-identity-broker` version `0.9.0` with its own images, using
the values from Journey 1. The seed journey creates the records listed in Story 3 scenario 1 and
obtains broker token **T1**:

```text
T1 (synthetic): eyJhbGciOiJFUzI1NiIsImtpZCI6ImtleS0yMDI2LTEyIn0...
header:  { "alg": "ES256", "kid": "key-2026-12" }
claims:  { "iss": "https://broker.example.com", "sub": "alice@example.com",
           "agent_id": "550e8400-e29b-41d4-a716-446655440000",
           "iat": 1798107600, "exp": 1798111200 }
```

**Step 2 — 10:21:00: probe traffic starts and reaches a steady state**

**Step 3 — 10:21:30: the suite upgrades to the candidate**

The migration hook runs first while both `0.9.0` pods keep serving. The Deployment then replaces
one pod at a time.

**Step 4 — 10:23:10: the rollout completes; probe traffic stops**

| Measure | Value | Required |
|---|---|---|
| Probe requests sent | 2 420 | — |
| Failed or `5xx` | 0 | 0 |
| Pods on candidate image | 2 of 2 | all |

**Step 5 — The suite checks data and key continuity**

```http
GET /oauth2/jwks.json HTTP/1.1
Host: broker-agentic-identity-broker.broker.svc:8000

HTTP/1.1 200 OK
Content-Type: application/json

{ "keys": [ { "kid": "key-2026-12", "kty": "EC", "crv": "P-256", ... } ] }
```

T1 verifies against the key with `kid` `key-2026-12`. The seeded agent is returned unchanged by
`GET /api/consent/agents/550e8400-e29b-41d4-a716-446655440000`.

**Observable result**: The run report lists zero failed probe requests and all seeded records as
readable. A failure names the first failed request with its timestamp, pod, and status.

### Journey 3 — An approval decided on one pod wakes a long-poll on another (User Story 4, Scenario 1)

**Cast**: Pods `broker-…-a` and `broker-…-b`. Gateway client authenticated by client assertion.
User `alice@example.com`, pending approval `7b1c1f0e-2d4a-4c1e-9a55-0f6f5a3c9e10` for agent
`550e8400-e29b-41d4-a716-446655440000`. Configuration: `approvals.sync_coalesce_window: "1s"`.

**Step 1 — 02:10:00.0: the gateway long-polls pod A**

```http
GET /api/approvals?principal=alice%40example.com HTTP/1.1
Host: <pod A>:8000
Authorization: Bearer <client assertion>
If-None-Match: "v41"
X-Long-Poll-Timeout: 60
```

The request stays open.

**Step 2 — 02:10:05.0: Alice approves through pod B**

```http
POST /api/approvals/7b1c1f0e-2d4a-4c1e-9a55-0f6f5a3c9e10/approve HTTP/1.1
Host: <pod B>:8000
X-Remote-User: alice@example.com
Content-Type: application/json

{ "persistence": "once" }

HTTP/1.1 200 OK
```

**Step 3 — by 02:10:08.0: the long-poll on pod A returns**

```http
HTTP/1.1 200 OK
ETag: "v42"
Content-Type: application/json

{ "data": { "pairs": [ { "principal": "alice@example.com",
    "agent_id": "550e8400-e29b-41d4-a716-446655440000",
    "approvals": [ { "id": "7b1c1f0e-2d4a-4c1e-9a55-0f6f5a3c9e10", "status": "approved", ... } ],
    "granted_permission_sets": ... } ] } }
```

**Observable result**: The response arrives about 1 to 3 seconds after the approval, far before the
60-second timeout. A `304` at 02:11:00 would mean the notification did not cross pods, and the
scenario fails.

### Journey 4 — A failing nightly run gives the maintainer what they need (FR-014 to FR-016)

**Cast**: Maintainer Sam. Nightly run on `main` at 02:00 UTC. Story 5 scenario 1 fails.

**Step 1 — 02:31: the scenario times out waiting for data requests to recover**

**Step 2 — the workflow collects diagnostics and uploads them**

Artifact `cluster-e2e-nightly-diagnostics` contains pod logs (current and previous containers),
events, and resource descriptions for the `broker` namespace, plus the JUnit report.

**Step 3 — 08:15: Sam opens the failed run**

The JUnit report names the failed scenario by its spec reference ("US5-1"). The broker log in the
artifact shows the connection errors after the PostgreSQL restart.

**Observable result**: Sam diagnoses the failure from the run page alone, without reproducing the
cluster locally.

## Requirements *(mandatory)*

### Functional Requirements

**Suite**

- **FR-001**: The repository MUST contain a cluster suite under `tests/e2e/kind/` that installs the
  Helm chart with built images into a kind cluster and asserts only through the release's Services,
  the Kubernetes API, Helm, and the database.
- **FR-002**: The suite MUST exercise the production images and the unmodified chart. It MUST NOT
  rely on test-only production APIs, test-only chart templates, or patched manifests.
- **FR-003**: Every acceptance scenario in this spec MUST map to exactly one test, and each test
  MUST carry its spec reference (for example "US3-3") in its name.
- **FR-004**: Scenarios MUST be isolated: each starts from a known namespace and database state and
  MUST NOT depend on the outcome or leftovers of another scenario.
- **FR-005**: The suite MUST provide probe traffic that reports every failed request with
  timestamp, target, and status, and that uses a connection path which survives pod replacement.
- **FR-006**: The suite MUST be able to address a specific pod as well as the load-balanced
  Service, so that cross-replica scenarios can choose where each request lands.
- **FR-007**: Mock third-party providers and clients needed by the scenarios MUST run inside the
  cluster and MUST reuse the existing mocks under `mocks/`.
- **FR-008**: Every external image, chart, manifest, and tool the suite uses MUST be pinned to an
  exact version or digest.

**Baseline and upgrade**

- **FR-009**: Upgrade scenarios MUST upgrade from the baseline to the candidate, and the run report
  MUST state which baseline version was used.
- **FR-010**: A deliberate compatibility break with the baseline MUST be declared in a reviewable
  file in the pull request, naming the affected scenarios and the reason. Undeclared failures MUST
  fail the run.

**Execution**

- **FR-011**: A single documented `just` recipe per tier MUST run the suite locally with only a
  container runtime and the tools from `just install-tools`, and MUST clean up the cluster it
  created.
- **FR-012**: A GitHub Actions workflow MUST run the PR tier (Stories 1 to 3) on pull requests that
  change the chart, migrations, Dockerfiles, runtime entry points, application code, the suite
  itself, or the workflow, and MUST be part of the required merge gate. When the tier does not
  run, the gate MUST still pass.
- **FR-013**: A scheduled workflow MUST run the nightly tier (Stories 4 and 5, plus the PR tier) on
  the default branch every night, and MUST be startable manually for any branch.
- **FR-014**: Every run MUST publish a JUnit report as an artifact, consistent with the existing
  container test workflow.
- **FR-015**: On failure, the workflow MUST upload cluster diagnostics as an artifact: pod logs
  including previous containers, events, and resource descriptions.
- **FR-016**: Diagnostics and reports MUST NOT contain credentials. Test keys and secrets MUST be
  generated per run and MUST NOT be reused from any real environment.
- **FR-017**: A failed nightly run MUST be visible to maintainers without them opening the Actions
  tab (for example an issue opened or updated by the workflow).
- **FR-018**: The workflows MUST follow the repository's workflow rules: pinned actions, least
  privilege permissions, no secrets for pull-request runs, and passing workflow lint.

**Replacement and documentation**

- **FR-019**: `scripts/validate-helm-chart.sh` and the `just helm-validate` recipe MUST be replaced
  by the cluster suite; documentation that names them MUST point to the new recipes.
- **FR-020**: `tests/AGENTS.md`, a new `tests/e2e/kind/AGENTS.md`, `CONTRIBUTING.md`, and
  `ARCHITECTURE.md` (End-to-End Testing Architecture) MUST describe the suite, its tiers, and when
  to add a scenario to it instead of to the in-process suites.
- **FR-021**: Product or chart defects that the PR-tier scenarios expose MUST be fixed within this
  feature when the fix is confined to the chart or to graceful termination. Any other defect MUST
  be recorded as an issue, and its scenario MUST stay failing-visible, not deleted or weakened.

### Configuration Requirements

This feature adds no broker configuration parameter. Chart values MAY change only where FR-021
requires it (for example rollout and termination settings). Any such change MUST update
`charts/agentic-identity-broker/values.yaml`, `values.schema.json`, the chart README, and
`docs/deployment/kubernetes.md` in the same pull request (Constitution Principle VII).

The values the suite installs with are part of the test fixtures. Journey 1, step 2 shows the
relevant keys.

### Security Requirements

- **SR-001**: The suite MUST install the chart with its default pod and container security
  contexts and MUST fail if a container would need them relaxed.
- **SR-002**: The suite MUST run the broker under a database role separate from the migration role
  and MUST verify that separation (Story 2, scenario 3).
- **SR-003**: Pull-request runs MUST work without repository secrets and with read-only repository
  permissions, including for pull requests from forks.
- **SR-004**: Scenarios that verify rejection (admin API on the end-user port, replayed assertion,
  rotated-out key) MUST assert the specific refusal, not only the absence of success.
- **SR-005**: Test fixtures MUST NOT weaken a security control to make a scenario pass, except
  settings the chart already documents as test-only (for example plain HTTP to in-cluster mocks),
  and each such setting MUST be listed in the suite's `AGENTS.md`.

### Key Entities

- **Candidate**: chart and images built from the commit under test.
- **Baseline**: chart and images of the release that upgrade scenarios start from.
- **Tier**: a named set of scenarios with its own trigger and time budget (PR, nightly).
- **Probe traffic**: the request stream used to measure availability during a disruption, with its
  record of failed requests.
- **Diagnostics bundle**: logs, events, and resource descriptions collected when a run fails.

These are test-suite terms. They do not enter the domain glossary in `ARCHITECTURE.md`.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: A pull request that breaks a fresh install, the deployed migration path, or an
  upgrade from the last release is blocked before merge; each of the 20 PR-tier scenarios fails
  when its defect is deliberately introduced.
- **SC-002**: The PR tier finishes within 15 minutes for 95% of runs, measured from job start to
  result, with a target of 10 minutes.
- **SC-003**: The nightly tier finishes within 45 minutes.
- **SC-004**: Over any 30 consecutive nightly runs on an unchanged commit, at most one run fails
  for a reason other than a product defect.
- **SC-005**: During the upgrade and node-drain scenarios, zero probe requests fail.
- **SC-006**: A maintainer can identify the failing scenario and read the relevant broker logs
  from a failed run within 5 minutes, without reproducing the run locally.
- **SC-007**: A contributor with a container runtime can run the PR tier locally with one command.
- **SC-008**: No check that `scripts/validate-helm-chart.sh` performed is lost; each is covered by
  a scenario or an existing rendering test.

## Assumptions

- **Baseline source**: The baseline is the latest release published to GHCR by `release.yml`. When
  none can be resolved (for example in a fork without releases), the baseline is built from the
  pull request's base commit. Nightly runs on the default branch use the latest published release.
- **Database in the cluster**: PR-tier scenarios use a plain PostgreSQL deployment at a pinned
  version in the chart's external-database mode. Operator mode is exercised only by Story 5
  scenario 5. In-cluster PostgreSQL connections may run without TLS; this is a fixture setting.
- **Readiness semantics are unchanged**: `/health` reports server state, and component health
  never changes its status code (`api/enduser/openapi.yaml`). The suite therefore does not require
  readiness to fail when PostgreSQL is lost; Story 5 scenario 3 checks error responses and
  stability instead. Changing probe semantics would be a separate, API-first feature.
- **Encryption**: Scenarios use the in-memory raw-key encryption mode. AWS KMS, DynamoDB branch
  keys, and IRSA are out of scope; the infra-backed integration suites cover the AWS path.
- **Out of scope**: ExtProc and agentgateway inside the cluster (the chart does not deploy them,
  and the Docker E2E suite covers the gateway path), smoke tests of published release artifacts,
  browser tests against the cluster, load and performance testing, and managed Kubernetes
  distributions.
- **Rollback scope**: `helm rollback` is tested for configuration-only differences. Rolling back
  across a schema change needs a manual down-migration and is not automated by the chart.
- **Expected findings**: The chart sets no rollout strategy, pre-stop delay, or termination grace
  period. Story 3 scenario 3 may fail at first for that reason; FR-021 puts the chart fix in scope.
- **Runner capacity**: Standard GitHub-hosted Linux runners are sufficient for a two-node kind
  cluster with PostgreSQL, two to three broker replicas, and the mocks.
- **Mocks**: The existing mock provider under `mocks/` can count refresh requests and be reached
  in-cluster, or can be extended to do so without changing production code.
