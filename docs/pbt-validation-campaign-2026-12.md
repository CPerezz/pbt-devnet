# PBT validation campaign report — December 2026

## Executive summary

Three PBT devnet runs completed successfully against the same clean harness commit and fixed client source commits:

| Run | Run ID | UTC interval | Result | Primary evidence |
|---|---|---|---|---|
| PBT from genesis | `20261204T135558Z` | 2026-12-04 14:07:44–14:31:12 | **PASS** | 8/8 clients answered, 6/6 depth-8 scenarios succeeded, 100/100 compared blocks agreed |
| Dual tree on empty state | `20261204T135558Z` | 2026-12-04 14:32:12–15:31:48 | **PASS** | All applicable verifier checks passed; 5 clients converged on fork block 255 |
| Dual tree on existing state | `20261206T073206Z` | 2026-12-06 07:32:24–09:07:54 | **PASS** | All verifier checks passed; three serial self-conversions caught up; 53 qualifying shadow samples |

All times in this report are UTC. The successful existing-state run used the merged offline profile with one recorded timing-only change: `fork_offset_seconds` was increased from `3000` to `3600`. This did not change the clients, topology, migration pairings, chaos schedule, scenarios, or verifier thresholds. It provided enough time to satisfy the full-run minimum of 50 all-non-null-equal shadow-root samples.

An earlier existing-state attempt using the unmodified 3000-second offset is intentionally excluded from the successful-run results. It had no root mismatch or migration failure, but only 34 qualifying shadow samples and was therefore classified `INCONCLUSIVE`.

These runs establish observed agreement for the configurations and scenarios described below. They are not exhaustive client qualification. Corrupted-input rejection, additional producer/consumer pairings, and claims about a separate snapshot-import run are outside this report.

## Source and build provenance

### Harness

- Repository: `https://github.com/CPerezz/pbt-devnet.git`
- Commit: `f3ffca2df33c0e35bb643be414c4892cc3ca39f0`
- Relationship to base: exact `origin/main` at campaign start
- Worktree state: clean for both successful campaign IDs (`harness-status.txt` is empty)
- Platform: Linux AMD64
- Genesis generator commit: `8fbb3a806abd34fc3858afce97b91801445f09d0`
- Besu migration wrapper: verified to use `--Xpbt-migration-self-convert`; the superseded snapshot-import wrapper was not used

### Execution-client source pins

| Component | Repository / branch | Commit |
|---|---|---|
| Geth | `CPerezz/go-ethereum`, `pbt` | `fb9925472f8b68792dc9e24bad63b9ac74a4b248` |
| Erigon | `erigontech/erigon`, `binary-trie` | `644bcbb25ba23adb02cb6d49aef8ee6050a333e4` |
| Nethermind | `NethermindEth/nethermind`, `pbt-state` | `8dd2540614bacb178333c8bc0577429a9bda582d` |
| Besu | `matkt/besu`, `main-pbt` | `668c7864275525e9ee9af7b7841d6c7477113909` |
| Besu stateless library | `besu-eth/besu-stateless`, `feat/partitioned-binary-trie` | `e49e3008ef35a6127850b66d01ada4da46adff88` |
| Genesis generator | EGG source checkout | `8fbb3a806abd34fc3858afce97b91801445f09d0` |

The client pins remained fixed across all three successful runs.

### Tool versions

| Tool | Version |
|---|---|
| Docker | 29.10.1, build `c48360f` |
| Kurtosis CLI | 1.23.0 |
| Go | 1.26.11, `linux/amd64` |
| OpenJDK | 25.0.5.1 |
| GNU Make | 4.4.1 |
| GNU timeout/coreutils | 9.7 |
| tmux | 3.5a |

The consensus client image in the profiles was `ethpandaops/lighthouse:glamsterdam-devnet-8`.

### Recorded local image identifiers

The campaign built the largest profile once before Run 1 and reused the verified BuildKit cache. These identifiers are host-local image IDs, not registry content digests; the pinned source commits above are the portable build provenance.

Before Runs 1 and 2:

| Image | Image ID | Created |
|---|---|---|
| `pbt-egg:local` | `sha256:7621bf792728fb8b93f25d24c1ee60633f3d51edf46d5ed2fbc7be8b2ce20575` | 2026-12-04T13:01:16.855979522Z |
| `besu-pbt:base` | `sha256:56cf3dac4eb26d89aaaaacf56a5bf3a748a2d570c68c1ab318efbe1feb690c95` | 2026-12-01T10:15:09.271403616Z |
| `besu-pbt:local` | `sha256:c5f45e9019a3ba972f6540bba74a96deab867261487151bddf2532c852d627c8` | 2026-12-04T12:54:52.520629558Z |

Before the successful existing-state retry:

| Image | Image ID | Created |
|---|---|---|
| `pbt-egg:local` | `sha256:e8a9a15422e3155875f02938784335b1a69747dec5d02134b7bf86c9aa1175c3` | 2026-12-04T13:01:16.855979522Z |
| `besu-pbt:base` | `sha256:9ab430d22f0706aa7e9b6b75e364d602c9e762db8229c872ece4abf2b7c073f9` | 2026-12-01T10:15:09.271403616Z |
| `besu-pbt:local` | `sha256:4607f667de5dccb2ad4fad24c26a1dcbbfcb91ccc7f672e73f06a5aada24d369` | 2026-12-04T12:54:52.520629558Z |

BuildKit recreated local manifest-list objects during cached builds, which explains the different host-local IDs despite identical creation timestamps and source pins.

## Run 1 — PBT from genesis

### Configuration

- Enclave: `pbt-genesis-20261204T135558Z`
- Effective profile: saved as `pbt-genesis-profile.yaml`
- Execution clients: three Geth, two Besu, two Erigon, one Nethermind
- Consensus clients: Lighthouse
- PBT was canonical from block 1; there was no MPT-to-PBT activation boundary
- Scenario depth: 8

Command:

```bash
make tree-at-genesis ENCLAVE=pbt-genesis-20261204T135558Z
```

### Scenario results

| Scenario | Minority victim | Result block | Orphaned blocks | Result |
|---|---|---:|---:|---|
| `code-sole` | `el-2-geth-lighthouse` | 38 | 5 | PASS — doomed code change absent everywhere |
| `code-shared` | `el-3-geth-lighthouse` | 58 | 1 | PASS — doomed change absent; shared blob still readable everywhere |
| `delegate` | `el-4-besu-lighthouse` | 82 | 1 | PASS |
| `account` | `el-5-besu-lighthouse` | 97 | 3 | PASS |
| `storage-add` | `el-6-erigon-lighthouse` | 114 | 2 | PASS |
| `storage-del` | `el-7-erigon-lighthouse` | 142 | 4 | PASS |

An auxiliary depth-1 proposer-fork attempt returned `no-reorg`; it is not counted among the six required state scenarios.

### Final checks

- All 8 execution clients answered.
- Chaos was quiesced with zero applied partitions and zero applied shaping rules.
- The recovery mesh was complete for 8/8 clients.
- Equal-height comparison covered blocks 79 through 178.
- Agreement: 100 blocks; divergence: 0 blocks.
- The monitor contained no unexpected `FINDING` entries.
- Result: **PASS**.

## Run 2 — dual tree on empty state

### Configuration

- Enclave: `dual-empty-20261204T135558Z`
- Effective profile: saved as `dual-empty-profile.yaml`
- Execution clients: Geth, Erigon, Geth, Besu, Nethermind
- Consensus clients: Lighthouse
- Dual-tree tracking began at genesis while MPT remained canonical.
- `binaryTrieTime`: 2026-12-04T15:04:49Z
- Final canonical fork block: 255
- Final fork-block hash: `0xfacf24a8d26ddfbff80ef2ca4a2222c00e557e514b6a9a0fbf18879618cf6a49`

Command:

```bash
timeout --signal=TERM --kill-after=180s 2h \
  make migration \
  ENCLAVE=dual-empty-20261204T135558Z \
  OUT="$HOME/pbt-campaign/runs/20261204T135558Z/dual-empty"
```

### Results

- Driver exit code: 0.
- All applicable verifier checks passed.
- 10/10 admitted partition operations healed within their class deadlines.
- The required deep pre-fork reorg reached depth 14.
- The straddle operation rewound nodes 2, 3, 4, and 5 across activation, with observed depths 10/7/7/9.
- All 5 clients converged on fork block 255; 8 provisional fork-block hashes were observed before convergence.
- 4 orphaned post-fork blocks were replaced by each node's canonical block.
- Boundary agreement covered 43 blocks in `[223, 265]` across all 5 nodes.
- Shadow-root coverage: 132 samples, 52 fully comparable and equal, 31 outside chaos windows, 11 near the boundary, and zero unwaived criticals.
- All 5 clients agreed at finalized height 411, at least 156 blocks after activation.
- 50 post-activation samples contained no unwaived root-mismatch warning.
- Three state injections were byte-identical across all 5 nodes.
- All six requested scenarios completed with `outcome=ok`.
- A deliberate Besu restart executed at 2026-12-04T14:52:51Z and recovered.
- Result: **PASS**.

The verifier records the offline-only checks (`artifact-produced`, `import-accepted`, `convert-shadow-agreement`, `swaps-serialized`, `replay-caught-up`, and `offline-coverage`) as `INCONCLUSIVE` because this online profile does not configure an offline lap. They are not applicable to Run 2 and are not failed checks.

## Run 3 — dual tree on existing state

### Configuration

- Enclave: `dual-existing-20261206T073206Z`
- Effective profile: saved as `dual-existing-profile.yaml`
- Base profile: `args/migration-offline.yaml`
- Timing-only override: `fork_offset_seconds: 3600` instead of `3000`
- Execution clients: Geth, Erigon, Geth, Besu, Nethermind, plus a non-validating Geth exporter
- Consensus clients: Lighthouse
- `binaryTrieTime`: 2026-12-06T08:35:34Z
- Final canonical fork block: 558
- Final fork-block hash: `0xb08211bda9df0f98fa0b32830323756f259f9e6e54b730a6c62092f0cf98c8ad`

The exact profile change was:

```diff
-  fork_offset_seconds: 3000
+  fork_offset_seconds: 3600
```

Command:

```bash
timeout --signal=TERM --kill-after=180s 4h \
  make lap \
  ENCLAVE=dual-existing-20261206T073206Z \
  ARGS="$HOME/pbt-campaign/runs/20261206T073206Z/dual-existing-profile.yaml" \
  OUT="$HOME/pbt-campaign/runs/20261206T073206Z/dual-existing"
```

### Producer and self-conversion pairings

Only one consumer converted at a time. Each caught up before the next consumer stopped.

| Producer | Consumer | Anchor | Consumer's converted block | Catch-up time | Result |
|---|---|---:|---:|---|---|
| Node 2, Erigon export | Node 3, Geth | 158 | 168 | 2026-12-06T08:08:36Z | PASS |
| Node 6, Geth conversion/export | Node 5, Nethermind | 159 | 184 | 2026-12-06T08:10:41Z | PASS |
| Node 6, Geth conversion/export | Node 4, Besu | 159 | 264 | 2026-12-06T08:11:46Z | PASS |

Producer roots:

- Erigon node 2 at anchor 158: `0x6361231e483261b97c797191b3a27c460ca4a299703d46b6cb5b175d6231e198`
- Geth node 6 at anchor 159: `0x617a81adaf6b636fb1ba6d8d6c09d2c11c29f8a8c481c47b31096b651548f62d`

The verifier confirmed that producer trailer, log, shadow, and RPC roots agreed. It also confirmed the three swaps were serialized, chaos-free, within budget, accepted by their consumers, and followed by replay catch-up.

### Results

- Driver exit code: 0.
- Every verifier check passed; there are no inconclusive checks in the successful retry.
- 10/10 admitted partition operations healed within their class deadlines.
- The required deep pre-fork reorg reached depth 12.
- The straddle operation rewound nodes 2, 3, 4, and 5 across activation, with observed depths 8/10/8/6.
- All 6 clients converged on fork block 558; 8 provisional fork-block hashes were observed before convergence.
- Boundary agreement covered 43 blocks in `[526, 568]` across all 6 nodes.
- Shadow-root coverage: 210 samples, 53 fully comparable and equal, 45 outside chaos windows, 15 near the boundary, and zero unwaived criticals.
- Pairwise post-conversion agreement covered 74 sampled blocks for Geth, 84 for Nethermind, and 42 for Besu.
- All 6 clients agreed at finalized height 749, at least 191 blocks after activation.
- 67 post-activation samples contained no unwaived root-mismatch warning.
- Three state injections were byte-identical across all 6 nodes.
- All six requested scenarios completed with `outcome=ok`.
- Result: **PASS**.

A monitor warning at the planned boundary was a timeout reading the disruption controller's state, not a root mismatch or client failure. The final verifier used the manifest and reported zero unwaived criticals.

## Reproduction procedure

### 1. Prepare a clean checkout and pinned sources

On the Linux AMD64 rig:

```bash
source "$HOME/pbt-campaign/env.sh"
cd "$HOME/pbt-campaign/pbt-devnet-campaign"

git fetch origin
git checkout --detach f3ffca2df33c0e35bb643be414c4892cc3ca39f0
test -z "$(git status --porcelain)"
```

`env.sh` must point the build variables at checkouts containing the exact commits listed in this report. Confirm them before building:

```bash
git -C "$PBT_GETH_SRC" rev-parse HEAD
git -C "$PBT_ERIGON_SRC" rev-parse HEAD
git -C "$PBT_NETHERMIND_SRC" rev-parse HEAD
git -C "$PBT_BESU_ROOT" rev-parse HEAD
git -C "$PBT_BESU_STATELESS" rev-parse HEAD
git -C "$PBT_EGG_SRC" rev-parse HEAD
```

Every checkout must be clean. Confirm that `besu-pbt:local` is built with the `--Xpbt-migration-self-convert` wrapper, not the superseded snapshot-import wrapper.

### 2. Build the largest profile once

```bash
TAG="$(date -u +%Y%m%dT%H%M%SZ)"
RUNS="$HOME/pbt-campaign/runs/$TAG"
mkdir "$RUNS"

set -o pipefail
make build ARGS=args/migration-offline.yaml 2>&1 | tee "$RUNS/build.log"

docker image inspect pbt-egg:local besu-pbt:base besu-pbt:local \
  --format '{{index .RepoTags 0}} {{.Id}} {{.Created}}' \
  | tee "$RUNS/preflight-images.txt"
```

Before each launch, check that the intended enclave name does not already exist:

```bash
kurtosis enclave ls
```

Use a unique enclave name and output directory for every attempt.

### 3. Reproduce PBT from genesis

```bash
make tree-at-genesis ENCLAVE="pbt-genesis-$TAG" \
  > "$RUNS/pbt-genesis-launch.log" 2>&1
```

Run each required scenario once, waiting for a completed `outcome=ok` before starting the next:

```bash
for scenario in code-sole code-shared delegate account storage-add storage-del; do
  make scenario ENCLAVE="pbt-genesis-$TAG" NAME="$scenario" DEPTH=8
  make chaos-status ENCLAVE="pbt-genesis-$TAG"
  # Poll chaos-status until this scenario has a completed outcome before continuing.
done
```

Quiesce chaos, wait for it to report idle and no applied faults, then restore the peer mesh and collect evidence:

```bash
CHAOS="$(kurtosis port print "pbt-genesis-$TAG" pbtchaos http)"
curl --fail --max-time 10 -X POST "$CHAOS/quiesce"
curl --fail --max-time 10 "$CHAOS/quiesce"

make repeer ENCLAVE="pbt-genesis-$TAG"
make chaos-status ENCLAVE="pbt-genesis-$TAG" > "$RUNS/pbt-genesis-chaos.json"
make status ENCLAVE="pbt-genesis-$TAG" > "$RUNS/pbt-genesis-status.txt"
timeout 15m make compare ENCLAVE="pbt-genesis-$TAG" BLOCKS=100 \
  > "$RUNS/pbt-genesis-compare.txt" 2>&1
kurtosis service logs "pbt-genesis-$TAG" pbtmonitor -a \
  > "$RUNS/pbt-genesis-monitor.log"
kurtosis service logs "pbt-genesis-$TAG" pbtchaos -a \
  > "$RUNS/pbt-genesis-chaos.log"
```

Pass criteria: every configured client answers; all six scenario outcomes are `ok`; all 100 equal-height blocks agree; chaos is idle with no applied faults; and the monitor contains no unexpected finding.

### 4. Reproduce the empty-state dual-tree run

```bash
timeout --signal=TERM --kill-after=180s 2h \
  make migration ENCLAVE="dual-empty-$TAG" OUT="$RUNS/dual-empty" \
  > "$RUNS/dual-empty-driver.log" 2>&1
printf '%s\n' "$?" > "$RUNS/dual-empty-exit.txt"
```

Inspect `summary.md`, `verdict.txt`, and `manifest.json`. Require every applicable check to pass; offline-only checks are not applicable to this profile.

### 5. Reproduce the successful existing-state run

Create an effective profile that changes only the fork offset:

```bash
cp args/migration-offline.yaml "$RUNS/dual-existing-profile.yaml"
sed -i 's/fork_offset_seconds: 3000/fork_offset_seconds: 3600/' \
  "$RUNS/dual-existing-profile.yaml"
diff -u args/migration-offline.yaml "$RUNS/dual-existing-profile.yaml" \
  > "$RUNS/profile-timing.patch" || test "$?" -eq 1
```

Verify the diff contains exactly the one timing change, then run:

```bash
timeout --signal=TERM --kill-after=180s 4h \
  make lap \
  ENCLAVE="dual-existing-$TAG" \
  ARGS="$RUNS/dual-existing-profile.yaml" \
  OUT="$RUNS/dual-existing" \
  > "$RUNS/dual-existing-driver.log" 2>&1
printf '%s\n' "$?" > "$RUNS/dual-existing-exit.txt"
```

Require all checks in `verdict.txt` to be `PASS`, including:

- at least 50 all-non-null-equal shadow samples;
- all three intended producer/consumer swaps present and `status=ok`;
- serialized swaps and replay catch-up;
- six successful scenarios;
- healed pre-fork, straddle, and post-fork chaos;
- fork-block convergence and finalized end-state agreement;
- zero unwaived root-mismatch warnings.

### 6. Preserve evidence before cleanup

For migration runs, retain the effective profile, generated public genesis, driver log, `summary.md`, `verdict.txt`, `manifest.json`, `swaps.json` where applicable, migration JSONL logs, client logs, timestamps, exit code, pins, image identifiers, and checksums. Download the genesis bundle before removing an enclave:

```bash
mkdir -p "$RUNS/dual-existing/generated"
kurtosis files download "dual-existing-$TAG" el_cl_genesis_data \
  "$RUNS/dual-existing/generated"

find "$RUNS/dual-existing/generated" -type f -print0 \
  | sort -z | xargs -0 sha256sum \
  > "$RUNS/dual-existing/generated.sha256"
```

Do not publish mnemonics, private keys, chain databases, or other secrets with logs.

## Evidence locations and checksums

The evidence is retained on the rig under:

- Runs 1 and 2: `/home/devops/pbt-campaign/runs/20261204T135558Z`
- Successful Run 3: `/home/devops/pbt-campaign/runs/20261206T073206Z`

### Decisive file checksums

| Evidence file | SHA-256 |
|---|---|
| Run 1 `pbt-genesis-result-summary.txt` | `53d21c6ff619d35a1583fe4167c67ea78ba650b46fc063a100595d916a09e2c4` |
| Run 1 `pbt-genesis-chaos.json` | `22fe096d4571db1fd9df61be2f8f7e1922297ecf550f5ac32e54d784f91f3464` |
| Run 1 `pbt-genesis-compare.txt` | `28ed3f380e894af8b13b26d91c42e1c7b22b0ec67d5e6e720c3c6471ffb2099e` |
| Run 1 `pbt-genesis-profile.yaml` | `46344c1521456b13ce0a8dffe1f1f927fb07a908d7e99dc6c41bf76713a7c77d` |
| Run 2 `result-summary.txt` | `daf421cc46e984c73bb6f9b0a24701f746f5ffc81ab88c812c94497bb5cf9032` |
| Run 2 `verdict.txt` | `103b816a808bbbfd906658f36f7b08c4028c3042e44bacf044bc3aa91a64e02e` |
| Run 2 `manifest.json` | `783626369448636465396a3a8fda22e07968bdf2328909115f6985cb280412bb` |
| Run 2 `dual-empty-profile.yaml` | `f05d57766900b0a7a17c77153d63b0acf81fe7f3e380725924b71d64f2b62833` |
| Run 3 `verdict.txt` | `65fd1e4eb3687e8ae9274c008a18c88b725e5c5e18810126fcd734251ea2a0eb` |
| Run 3 `manifest.json` | `34be02b28e92bd23ebd5eaeab4f40f638d8f4441929de6cd26344ac8560fd6e3` |
| Run 3 `swaps.json` | `aa27653fae36ec868de865ce72e5fc3d5d732d49d6d5ca7e23342d083b9e01bc` |
| Run 3 `dual-existing-profile.yaml` | `58415e54869b20671d7cdaf1d2ee62daaa70c1256db6a7b7c2fc0c09a81f29bc` |
| Run 3 `profile-timing.patch` | `ff655946500f311cc5eca195c15d05f98eb060247363c678937fcc099e06521f` |

The successful Run 3 genesis checksums are in `dual-existing/generated.sha256`; its key evidence index is `dual-existing/key-evidence.sha256`. Notable public-genesis checksums are:

- `genesis.json`: `a31d5a137465ab50af433b370d4f01e70092572bde89996b05b014fc3ef3ed75`
- `genesis.ssz`: `73d9d179ec8cc245765f98a2a461f0adc22fc8b00024df77da0551c2da92461b`
- `config.yaml`: `e561fc833095d7b27b434f037a11522dfba4f0c582decf99ff53a404378b9c42`

## Conclusion

Across the three successful runs, the selected Geth, Erigon, Nethermind, and Besu builds remained in canonical agreement through direct PBT operation, online dual-tree activation, serial offline self-conversion, planned restarts, partitions, boundary-straddling reorgs, and the six required state scenarios. No unwaived root mismatch was observed. The successful existing-state retry met the full shadow-sample coverage threshold without relaxing the verifier.
