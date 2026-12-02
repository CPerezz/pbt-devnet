package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CPerezz/pbt-devnet/internal/migmon"
	"github.com/CPerezz/pbt-devnet/internal/migsched"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// --- requireOffline: every offline check routes through this -----------------

func TestRequireOffline(t *testing.T) {
	cases := []struct {
		name string
		v    *verifier
		want verdict
	}{
		{"no --manifest given", &verifier{}, verdictInconclusive},
		{"manifest unreadable", &verifier{manifestPath: "x", manifestErr: errors.New("boom")}, verdictInconclusive},
		{"manifest has no offline block", &verifier{manifestPath: "x", manifest: &lapManifest{}}, verdictInconclusive},
		{"offline present but disabled", &verifier{manifestPath: "x", manifest: &lapManifest{Offline: &migmon.Offline{Enabled: false}}}, verdictInconclusive},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, r, msg := c.v.requireOffline()
			if r != c.want {
				t.Fatalf("want %s, got %s: %s", c.want, r, msg)
			}
		})
	}
}

// --- replay-caught-up corroboration ----------------------------------------

// Caught up means within CaughtUpLag of the chain tip (node 1's head), not of the
// consumer's own head, which right after its restart is as stale as its cursor
// (2026-10-05 lap 4: Nethermind at cursor = head 222 while the tip was 229).
func TestLifecycleCaughtUpMeasuresAgainstTheTip(t *testing.T) {
	at := func(kind, node string, sec int64, n uint64, cursor uint64) migmon.Event {
		e := ev(kind, node, sec)
		e.Number = n
		if kind == migmon.EvProgress {
			raw, err := json.Marshal(migmon.MigrationProgress{Phase: migmon.PhaseRunning,
				Binary: &migmon.DirectionProgress{Phase: migmon.DirSynced, Cursor: migmon.FlexUint64(cursor)}})
			if err != nil {
				t.Fatal(err)
			}
			e.Raw = raw
		}
		return e
	}
	const tipNode, consumer = "el-1-geth-lighthouse", "el-5-nethermind-lighthouse"
	stale := []migmon.Event{
		at(migmon.EvHead, tipNode, 100, 229, 0),
		at(migmon.EvHead, consumer, 101, 222, 0),
		at(migmon.EvProgress, consumer, 101, 0, 222),
	}
	if (&verifier{monitor: stale}).lifecycleCaughtUp(5, time.Unix(50, 0)) {
		t.Fatal("cursor at the consumer's own stale head, 7 behind the tip, corroborated caught_up")
	}
	synced := append(stale, at(migmon.EvProgress, consumer, 110, 0, 227))
	if !(&verifier{monitor: synced}).lifecycleCaughtUp(5, time.Unix(50, 0)) {
		t.Fatal("cursor within CaughtUpLag of the tip did not corroborate caught_up")
	}
}

// --- swaps-serialized -------------------------------------------------------

func TestCheckSwapsSerialized(t *testing.T) {
	dump := migsched.Dump{Profile: "p", Fork: testFork, Anchor: 1, Ops: []migsched.DumpOp{
		{Name: "op1", Class: "short", Start: 5000, End: 5100, Victims: []int{4}},
	}}
	offline := func() *migmon.Offline {
		return &migmon.Offline{Enabled: true, Consumers: []migmon.OfflineConsumer{
			{Node: 5, TimeoutSeconds: 900}, {Node: 3, TimeoutSeconds: 900},
		}}
	}
	run := func(t *testing.T, swaps []migmon.SwapRecord) (verdict, string) {
		t.Helper()
		v := &verifier{
			manifestPath: "x",
			manifest:     &lapManifest{Offline: offline(), Swaps: swaps},
			chaos:        []migmon.Event{scheduleEvent(t, dump)},
		}
		return v.checkSwapsSerialized(context.Background())
	}

	t.Run("ok: two serialized, chaos-free, within budget", func(t *testing.T) {
		r, evidence := run(t, []migmon.SwapRecord{
			{Node: 5, StopAt: 1000, StartAt: 1010, CaughtUpAt: 1200},
			{Node: 3, StopAt: 2000, StartAt: 2010, CaughtUpAt: 2200},
		})
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
	})

	t.Run("ok: back-to-back successful swaps don't double-pad into a false overlap", func(t *testing.T) {
		r, evidence := run(t, []migmon.SwapRecord{
			{Node: 5, StopAt: 1000, CaughtUpAt: 1200},
			{Node: 3, StopAt: 1210, CaughtUpAt: 1300},
		})
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
	})

	t.Run("overlap: two consumer windows intersect", func(t *testing.T) {
		r, evidence := run(t, []migmon.SwapRecord{
			{Node: 5, StopAt: 1000, StartAt: 1010, CaughtUpAt: 1200},
			{Node: 3, StopAt: 1100, StartAt: 1110, CaughtUpAt: 1300},
		})
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "overlap") {
			t.Fatalf("evidence %q missing overlap reason", evidence)
		}
	})

	t.Run("node 1 targeted: fails", func(t *testing.T) {
		r, evidence := run(t, []migmon.SwapRecord{
			{Node: 1, StopAt: 1000, StartAt: 1010, CaughtUpAt: 1200},
		})
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "node 1") {
			t.Fatalf("evidence %q missing node-1 reason", evidence)
		}
	})

	t.Run("inside an admitted op: fails", func(t *testing.T) {
		r, evidence := run(t, []migmon.SwapRecord{
			{Node: 5, StopAt: 5000, StartAt: 5010, CaughtUpAt: 5050},
		})
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "admitted op") {
			t.Fatalf("evidence %q missing admitted-op reason", evidence)
		}
	})

	t.Run("over budget: caught up past its timeout", func(t *testing.T) {
		r, evidence := run(t, []migmon.SwapRecord{
			{Node: 5, StopAt: 1000, StartAt: 1010, CaughtUpAt: 3000},
		})
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "timeout") {
			t.Fatalf("evidence %q missing timeout reason", evidence)
		}
	})

	// The 2026-10-05 lap 3 shape: node 5 timed out, so node 3 was skipped as too late
	// and never stopped. That is no serialization fault.
	t.Run("skipped swap never stopped: not a serialization fault", func(t *testing.T) {
		r, evidence := run(t, []migmon.SwapRecord{
			{Node: 5, Status: migmon.StepTimeout, StopAt: 1000, StartAt: 1010},
			{Node: 3, Status: migmon.StepSkipped, Detail: "too late"},
		})
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
	})
}

// --- import-accepted ---------------------------------------------------------

func TestCheckImportAccepted(t *testing.T) {
	root := "0x" + strings.Repeat("5", 64)

	run := func(t *testing.T, elName string, swap migmon.SwapRecord, files map[string]string, monitor ...migmon.Event) (verdict, string) {
		t.Helper()
		dir := t.TempDir()
		for name, body := range files {
			writeFile(t, filepath.Join(dir, swap.EvidenceDir, name), body)
		}
		v := &verifier{
			manifestPath: "x", artifactsDir: dir,
			monitor:  append([]migmon.Event{ev(migmon.EvHead, elName, 0)}, monitor...),
			manifest: &lapManifest{Offline: &migmon.Offline{Enabled: true}, Swaps: []migmon.SwapRecord{swap}},
		}
		return v.checkImportAccepted(context.Background())
	}
	const tip, consumer = "el-1-geth-lighthouse", "el-3-geth-lighthouse"
	at := func(kind, node string, tm int64, number uint64, phase string) migmon.Event {
		e := ev(kind, node, tm)
		e.Number, e.Phase = number, phase
		return e
	}

	// gethBoot is a geth consumer's log from its swap boot: fed only the producer's
	// preimages and anchor, it converts its own state and logs "Conversion complete"
	// naming its own block P, not the producer's anchor.
	gethBoot := func(p string, extra ...string) map[string]string {
		lines := []string{
			"INFO [10-14|11:59:00.000] Imported new potential chain segment     number=700",
			"pbt-swap: starting with --pbt.import.preimages=/data/geth/execution-data/pbt-swap/preimages.bin --pbt.import.anchor=0xab --pbt.import.force",
			"INFO [10-14|12:00:00.000] HTTP server started                      endpoint=127.0.0.1:8545",
			"INFO [10-14|12:00:02.000] Conversion complete                      anchor=" + p + " hash=0xcc binaryRoot=" + root,
		}
		return map[string]string{"docker.log": strings.Join(append(lines, extra...), "\n") + "\n"}
	}
	gethSwap := migmon.SwapRecord{Node: 3, Producer: 2, Anchor: 812, FinalizedAtStop: 812, StartAt: 100, EvidenceDir: "consumer-node-3"}

	t.Run("geth: own block past the anchor, followed while converting: accepted", func(t *testing.T) {
		r, evidence := run(t, consumer, gethSwap, gethBoot("950"),
			at(migmon.EvHead, tip, 101, 900, ""),
			at(migmon.EvProgress, consumer, 102, 0, migmon.PhaseImporting),
			at(migmon.EvHead, consumer, 102, 895, ""), // still catching up after the restart
			at(migmon.EvHead, consumer, 104, 899, ""),
			at(migmon.EvHead, tip, 106, 901, ""),
			at(migmon.EvHead, consumer, 106, 901, ""),
			at(migmon.EvProgress, consumer, 108, 0, migmon.PhaseRunning))
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "head 895 -> 901 in 3 samples") || !strings.Contains(evidence, "converted its own block 950 (anchor 812)") {
			t.Fatalf("evidence %q missing the conversion window or its block", evidence)
		}
	})

	t.Run("geth: head left by the restart while the beacon client is silent: accepted", func(t *testing.T) {
		r, evidence := run(t, consumer, gethSwap, gethBoot("950"),
			at(migmon.EvHead, tip, 101, 900, ""),
			at(migmon.EvProgress, consumer, 102, 0, migmon.PhaseImporting),
			at(migmon.EvHead, consumer, 102, 899, ""), // where the restart left it, within reach
			at(migmon.EvHead, tip, 120, 905, ""),
			at(migmon.EvHead, consumer, 120, 899, ""), // no blocks fed yet
			at(migmon.EvHead, tip, 160, 911, ""),
			at(migmon.EvHead, consumer, 160, 911, ""), // fed again, caught up, converts
			at(migmon.EvProgress, consumer, 162, 0, migmon.PhaseRunning))
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
	})

	for _, tc := range []struct {
		name, want string
		files      map[string]string
		monitor    []migmon.Event
	}{
		{"no Conversion complete line", `no "Conversion complete`, map[string]string{"docker.log": "pbt-swap: starting with --pbt.import.force\n"}, nil},
		{"converted before the anchor", "before the anchor 812", gethBoot("800"), nil},
		{"restarted after the swap", "restarted after the swap", gethBoot("950", "pbt-swap: starting with --pbt.import.force"), nil},
		{"error logged", "logged: ERROR[", gethBoot("950", "ERROR[10-14|12:00:03.000] Binary tree import failed err=boom"), nil},
		{"fell behind while converting", "behind node 1", gethBoot("950"), []migmon.Event{
			at(migmon.EvHead, tip, 101, 900, ""),
			at(migmon.EvProgress, consumer, 102, 0, migmon.PhaseImporting),
			at(migmon.EvHead, consumer, 102, 899, ""),
			at(migmon.EvHead, consumer, 104, 900, ""), // following again
			at(migmon.EvHead, tip, 108, 905, ""),
			at(migmon.EvHead, consumer, 108, 900, ""), // caught up, then stalled while converting
			at(migmon.EvProgress, consumer, 110, 0, migmon.PhaseRunning)}},
	} {
		t.Run("geth: "+tc.name+": fails", func(t *testing.T) {
			r, evidence := run(t, consumer, gethSwap, tc.files, tc.monitor...)
			if r != verdictFail {
				t.Fatalf("want fail, got %s: %s", r, evidence)
			}
			if !strings.Contains(evidence, tc.want) {
				t.Fatalf("evidence %q missing %q", evidence, tc.want)
			}
		})
	}

	besuSwap := migmon.SwapRecord{Node: 4, Producer: 6, Anchor: 812, FinalizedAtStop: 812, EvidenceDir: "consumer-node-4"}
	const besu = "el-4-besu-lighthouse"
	for _, tc := range []struct {
		name, log, want string
	}{
		// besu's first boot had no binary column; only the swap boot is judged.
		{"converted its finalized block: accepted", "INFO | PbtMigrator | PBT migrator stopped: no snapshot (--Xpbt-snapshot-file), no self-conversion\n" +
			"pbt-swap: starting with --Xpbt-migration-self-convert=true --Xpbt-snapshot-anchor-block-hash=0xab\n" +
			"INFO | PbtMigrator | PBT migrator bootstrapped from self-conversion at block 870 (leaves=9, codes=2, root=" + root + ")\n", ""},
		{"rejected: fails", "pbt-swap: starting with --Xpbt-migration-self-convert=true\n" +
			"ERROR | PbtMigrator | PBT self-conversion rejected, migrator stopped: root mismatch\n", "refusal logged"},
		{"converted before the anchor: fails", "pbt-swap: starting with --Xpbt-migration-self-convert=true\n" +
			"INFO | PbtMigrator | PBT migrator bootstrapped from self-conversion at block 700 (leaves=9, codes=2, root=" + root + ")\n", "before the anchor 812"},
		{"a snapshot bootstrap is no self-conversion: fails", "pbt-swap: starting with --Xpbt-snapshot-file=x\n" +
			"INFO | PbtMigrator | PBT migrator bootstrapped from snapshot at block 812 (leaves=9, codes=2, root=" + root + ")\n", `no "PBT migrator bootstrapped from self-conversion`},
	} {
		t.Run("besu: "+tc.name, func(t *testing.T) {
			r, evidence := run(t, besu, besuSwap, map[string]string{"docker.log": tc.log})
			if tc.want == "" {
				if r != verdictPass {
					t.Fatalf("want pass, got %s: %s", r, evidence)
				}
				return
			}
			if r != verdictFail || !strings.Contains(evidence, tc.want) {
				t.Fatalf("want a fail naming %q, got %s: %s", tc.want, r, evidence)
			}
		})
	}

	t.Run("swap skipped: fails with its detail, no log reading", func(t *testing.T) {
		// No files given: if the check tried to read a log anyway it would fail with
		// an "open ...: no such file" error instead of this detail.
		swap := migmon.SwapRecord{Node: 5, Status: migmon.StepSkipped, Detail: "producer 6 failed", EvidenceDir: "consumer-node-5"}
		r, evidence := run(t, "el-5-nethermind-lighthouse", swap, nil)
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "swap skipped: producer 6 failed") {
			t.Fatalf("evidence %q missing the skip detail", evidence)
		}
	})

	nethermindSwap := migmon.SwapRecord{Node: 5, Producer: 6, Anchor: 812, FinalizedAtStop: 812, EvidenceDir: "consumer-node-5"}
	const nethermind = "el-5-nethermind-lighthouse"
	// The container's first boot (seeded from genesis) logged its own success at block 0, in
	// colour; the swap boot imports its persisted flat state at 870, past the anchor.
	genesisBoot := "EIP-8347 migration: flat state at StateId { BlockNumber = 0, StateRoot = 0x1a\x1b[97m }\x1b[0m, PBT state at StateId { BlockNumber = 0, StateRoot = 0x1a\x1b[97m }.\x1b[0m\n"
	selfImport := func(p string) string {
		return "pbt-swap: starting with --Pbt.MigrationPreimagesPath=/data/nethermind/execution-data/pbt-swap/preimages.bin --Pbt.MigrationAnchor=812\n" +
			"Importing PBT state at the flat state StateId { BlockNumber = " + p + ", StateRoot = 0xaaa } through the preimages of 812 (0xab).\n" +
			"Imported the PBT state at " + p + " (0xcd) with root " + root + ": 1,355 accounts and 15,402 slots in 00:00:01.\n" +
			"EIP-8347 migration: flat state at StateId { BlockNumber = " + p + ", StateRoot = 0xaaa\x1b[97m }\x1b[0m, PBT state at StateId { BlockNumber = " + p + ", StateRoot = " + root + "\x1b[97m }.\x1b[0m\n"
	}
	for _, tc := range []struct {
		name, log, want string
	}{
		{"the swap boot's self import is judged, not the genesis boot's: accepted", genesisBoot + selfImport("870"), ""},
		// A plain restart after the swap boots again and reuses the PBT database: the first
		// marker keeps the swap boot's own success lines.
		{"a later reuse boot still passes", genesisBoot + selfImport("870") +
			"pbt-swap: starting with --Pbt.MigrationAnchor=812\n" +
			"PBT state already populated; skipping the self import.\n", ""},
		{"refusal logged: fails", "pbt-swap: starting with --Pbt.MigrationAnchor=812\n" +
			"Migration anchor is not present in the trusted canonical chain\n", "refusal logged"},
		{"imported before the anchor: fails", genesisBoot + selfImport("700"), "before the anchor 812"},
		{"a success line without a self import: fails", genesisBoot + "pbt-swap: starting with --Pbt.MigrationAnchor=812\n" +
			"EIP-8347 migration: flat state at StateId { BlockNumber = 870, StateRoot = 0xaaa }, PBT state at StateId { BlockNumber = 812, StateRoot = " + root + " }.\n", `no "Imported the PBT state at`},
		{"no boot marker: fails", genesisBoot, "no swap boot to judge"},
	} {
		t.Run("nethermind: "+tc.name, func(t *testing.T) {
			r, evidence := run(t, nethermind, nethermindSwap, map[string]string{"docker.log": tc.log})
			if tc.want == "" {
				if r != verdictPass {
					t.Fatalf("want pass, got %s: %s", r, evidence)
				}
				return
			}
			if r != verdictFail || !strings.Contains(evidence, tc.want) {
				t.Fatalf("want a fail naming %q, got %s: %s", tc.want, r, evidence)
			}
		})
	}
}

// --- convert-shadow-agreement --------------------------------------------------

func TestCheckConvertShadowFromP(t *testing.T) {
	root := "0x" + strings.Repeat("5", 64)
	const consumer, other = "el-3-geth-lighthouse", "el-5-nethermind-lighthouse"
	gethBoot := func(p string) map[string]string {
		return map[string]string{"docker.log": "pbt-swap: starting with --pbt.import.force\n" +
			"INFO [10-14|12:00:02.000] Conversion complete anchor=" + p + " hash=0xcc binaryRoot=" + root + "\n"}
	}
	swap := migmon.SwapRecord{Node: 3, Producer: 2, Anchor: 812, FinalizedAtStop: 812, EvidenceDir: "consumer-node-3"}
	sample := func(tm int64, number uint64, roots map[string]string) migmon.Event {
		e := ev(migmon.EvSample, "", tm)
		e.Number, e.Roots = number, roots
		return e
	}

	runWithChaos := func(t *testing.T, files map[string]string, chaos []migmon.Event, monitor ...migmon.Event) (verdict, string) {
		t.Helper()
		dir := t.TempDir()
		for name, body := range files {
			writeFile(t, filepath.Join(dir, swap.EvidenceDir, name), body)
		}
		v := &verifier{
			manifestPath: "x", artifactsDir: dir,
			els:      []el{{name: consumer, url: "http://el3"}, {name: other, url: "http://el5"}},
			monitor:  monitor,
			chaos:    chaos,
			manifest: &lapManifest{Offline: &migmon.Offline{Enabled: true}, Swaps: []migmon.SwapRecord{swap}},
		}
		return v.checkConvertShadowFromP(context.Background())
	}
	run := func(t *testing.T, files map[string]string, monitor ...migmon.Event) (verdict, string) {
		t.Helper()
		return runWithChaos(t, files, nil, monitor...)
	}

	t.Run("no swap: inconclusive", func(t *testing.T) {
		v := &verifier{manifestPath: "x", manifest: &lapManifest{Offline: &migmon.Offline{Enabled: true}}}
		if r, _ := v.checkConvertShadowFromP(context.Background()); r != verdictInconclusive {
			t.Fatalf("want inconclusive, got %s", r)
		}
	})

	t.Run("agrees at every sampled block >= its own block P: pass", func(t *testing.T) {
		r, evidence := run(t, gethBoot("950"),
			sample(900, 940, map[string]string{consumer: "0xaa", other: "0xaa"}), // before P: not checked
			sample(960, 960, map[string]string{consumer: root, other: root}),
			sample(970, 980, map[string]string{consumer: root, other: root}))
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "2 sampled block(s)") {
			t.Fatalf("evidence %q missing the sampled-block count", evidence)
		}
	})

	t.Run("disagrees at a block >= P: fails", func(t *testing.T) {
		r, evidence := run(t, gethBoot("950"),
			sample(960, 960, map[string]string{consumer: root, other: root}),
			sample(970, 980, map[string]string{consumer: "0xbad", other: root}))
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "block 980") || !strings.Contains(evidence, "0xbad") {
			t.Fatalf("evidence %q missing the mismatch", evidence)
		}
	})

	// The convert lap of 2026-12-03: one second after the straddle heal, erigon still
	// answered for its own island's blocks; every later sample of them agreed.
	t.Run("a split inside a chaos window is not judged; one outside still fails", func(t *testing.T) {
		chaos := []migmon.Event{ev(migmon.EvIsolate, "node-5", 900), ev(migmon.EvHeal, "node-5", 1000)}
		r, evidence := runWithChaos(t, gethBoot("950"), chaos,
			sample(1001, 960, map[string]string{consumer: root, other: "0xisland"}),
			sample(1060, 960, map[string]string{consumer: root, other: root}))
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
		r, evidence = runWithChaos(t, gethBoot("950"), chaos,
			sample(1060, 960, map[string]string{consumer: root, other: "0xbad"}))
		if r != verdictFail || !strings.Contains(evidence, "0xbad") {
			t.Fatalf("want a fail past the window's slop, got %s: %s", r, evidence)
		}
	})

	t.Run("no sample at or after P: fails", func(t *testing.T) {
		r, evidence := run(t, gethBoot("950"),
			sample(900, 940, map[string]string{consumer: "0xaa", other: "0xaa"}))
		if r != verdictFail || !strings.Contains(evidence, "no monitor shadow sample") {
			t.Fatalf("want a no-sample fail, got %s: %s", r, evidence)
		}
	})

	t.Run("no success line to read P from: fails", func(t *testing.T) {
		r, evidence := run(t, map[string]string{"docker.log": "pbt-swap: starting with --pbt.import.force\n"})
		if r != verdictFail || !strings.Contains(evidence, "no success line") {
			t.Fatalf("want a missing-P fail, got %s: %s", r, evidence)
		}
	})
}

// --- artifact-produced --------------------------------------------------------

func TestCheckArtifactProduced(t *testing.T) {
	const anchor = uint64(812)
	anchorHash := "0x" + strings.Repeat("a", 64)
	anchorStateRoot := "0x" + strings.Repeat("9", 64)
	genesisRoot := "0x" + strings.Repeat("0", 64)
	trailerRoot := common.HexToHash("0x" + strings.Repeat("5", 64))
	rootHex := trailerRoot.Hex()
	otherRoot := common.HexToHash("0x" + strings.Repeat("6", 64)).Hex()

	els := []el{{name: "el-6-geth-lighthouse", url: "http://el6"}}
	fetch := fakeFetcher(t, map[string]json.RawMessage{
		rpcKey("http://el6", "eth_getBlockByNumber", hexutil.EncodeUint64(anchor), false): blockJSON(anchorHash, anchorStateRoot),
	})

	run := func(t *testing.T, shadowRoots map[string]string, snapshotTrailer common.Hash) (verdict, string) {
		t.Helper()
		dir := t.TempDir()
		data := append([]byte{0x07}, snapshotTrailer.Bytes()...)
		writeFile(t, filepath.Join(dir, "node-6", "pbt-snapshot.bin"), string(data))
		writeFile(t, filepath.Join(dir, "node-6", "export.log"),
			"Export complete block=812 binaryRoot="+rootHex+"\n")
		producer := migmon.ProducerRecord{
			Node: 6, Kind: "geth-convert", Status: "ok",
			Anchor: anchor, AnchorHash: anchorHash, AnchorStateRoot: anchorStateRoot, PbtRoot: rootHex,
			ShadowRoots: shadowRoots, Dir: "node-6",
		}
		v := &verifier{
			manifestPath: "x", artifactsDir: dir, els: els, fetch: fetch, T: 1000,
			pins:     map[string]string{"genesis_state_root": genesisRoot},
			manifest: &lapManifest{Offline: &migmon.Offline{Enabled: true}, Producers: []migmon.ProducerRecord{producer}},
		}
		return v.checkArtifactProduced(context.Background())
	}

	agreeing := map[string]string{"el-1-geth-lighthouse": rootHex, "el-5-nethermind-lighthouse": rootHex}

	t.Run("ok: trailer matches, shadow roots agree across 2 clients", func(t *testing.T) {
		r, evidence := run(t, agreeing, trailerRoot)
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
	})

	t.Run("snapshot trailer mismatch: fails", func(t *testing.T) {
		r, evidence := run(t, agreeing, common.HexToHash(otherRoot))
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "snapshot trailer") {
			t.Fatalf("evidence %q missing trailer reason", evidence)
		}
	})

	t.Run("shadow roots dissent: fails", func(t *testing.T) {
		dissenting := map[string]string{"el-1-geth-lighthouse": rootHex, "el-5-nethermind-lighthouse": otherRoot}
		r, evidence := run(t, dissenting, trailerRoot)
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "!= pbt_root") {
			t.Fatalf("evidence %q missing dissent reason", evidence)
		}
	})

	t.Run("shadow roots too few distinct clients: fails", func(t *testing.T) {
		tooFew := map[string]string{"el-1-geth-lighthouse": rootHex, "el-4-besu-lighthouse": ""}
		r, evidence := run(t, tooFew, trailerRoot)
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "distinct client") {
			t.Fatalf("evidence %q missing too-few reason", evidence)
		}
	})
}

// --- waivers extend to offline swap/producer windows -------------------------

func TestWaiverWindowsCoverSwapAndProducerDowntime(t *testing.T) {
	sample := ev(migmon.EvSample, "", 1150)
	warn := ev(migmon.EvWarn, "el-5-nethermind-lighthouse", 1150)
	warn.Finding = migmon.FindingRootMismatch

	t.Run("no offline manifest: unwaived, fails", func(t *testing.T) {
		v := &verifier{monitor: []migmon.Event{sample, warn}}
		r, evidence := v.checkPostForkSamples(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail (nothing to waive it), got %s: %s", r, evidence)
		}
	})

	t.Run("root-mismatch inside the consumer's swap window: waived, passes", func(t *testing.T) {
		manifest := &lapManifest{
			Offline: &migmon.Offline{Enabled: true},
			Swaps:   []migmon.SwapRecord{{Node: 5, StopAt: 1000, CaughtUpAt: 1200}},
		}
		v := &verifier{monitor: []migmon.Event{sample, warn}, manifestPath: "x", manifest: manifest}
		r, evidence := v.checkPostForkSamples(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass (waived by node 5's swap window), got %s: %s", r, evidence)
		}
	})

	t.Run("root-mismatch inside the producer's downtime window: waived, passes", func(t *testing.T) {
		manifest := &lapManifest{
			Offline:   &migmon.Offline{Enabled: true},
			Producers: []migmon.ProducerRecord{{Node: 5, DownFrom: 1000, DownTo: 1200}},
		}
		v := &verifier{monitor: []migmon.Event{sample, warn}, manifestPath: "x", manifest: manifest}
		r, evidence := v.checkPostForkSamples(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass (waived by node 5's producer downtime window), got %s: %s", r, evidence)
		}
	})
}
