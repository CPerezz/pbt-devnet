package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CPerezz/pbt-devnet/internal/migmon"
	"github.com/CPerezz/pbt-devnet/internal/migsched"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

func rpcKey(url, method string, params ...any) string {
	return url + "|" + method + "|" + fmt.Sprintf("%v", params)
}

// fakeFetcher answers canned responses keyed by rpcKey, and fails the test
// on an unexpected call — RPC-dependent checks are factored through the
// `fetcher` type precisely so tests never touch a network.
func fakeFetcher(t *testing.T, responses map[string]json.RawMessage) fetcher {
	t.Helper()
	return func(ctx context.Context, url, method string, out any, params ...any) error {
		raw, ok := responses[rpcKey(url, method, params...)]
		if !ok {
			t.Fatalf("fake fetcher: no response stubbed for %s", rpcKey(url, method, params...))
		}
		return json.Unmarshal(raw, out)
	}
}

func ev(kind, node string, tm int64) migmon.Event {
	return migmon.Event{Kind: kind, Node: node, Time: time.Unix(tm, 0).UTC()}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// --- schedule-driven fixtures shared by partitions-healed/prefork-deep-reorg/straddle-rewind -----------------------

const testFork = int64(100000)

// straddleTestOps is a schedule with a deep op isolating a pair of lights
// together, a short op isolating a single light, and a mutual straddle
// putting every light (2,3,4) on its own island against anchor 1; chaos
// events name victims "node-<i>" and attributeWindows resolves them back
// to these ops.
func straddleTestOps() []migsched.DumpOp {
	return []migsched.DumpOp{
		{Name: "pre1", Class: "deep", Start: 1000, End: 1100, Victims: []int{2, 3}},
		{Name: "pre2", Class: "short", Start: 2000, End: 2100, Victims: []int{4}},
		{Name: "straddle1", Class: "straddle", Start: testFork - 50, End: testFork + 50, HoldUntil: testFork + 90, Victims: []int{2, 3, 4}, Mutual: true},
	}
}

func scheduleEvent(t *testing.T, d migsched.Dump) migmon.Event {
	t.Helper()
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return migmon.Event{Kind: migmon.EvSchedule, Time: time.Unix(d.Genesis, 0).UTC(), Raw: raw}
}

func reorgEv(node string, tm int64, depth int) migmon.Event {
	e := ev(migmon.EvReorg, node, tm)
	e.Detail = fmt.Sprintf("0xold -> 0xnew (depth %d)", depth)
	return e
}

// baselineChaosAndMonitor isolates and heals every straddleTestOps window on
// time, each corroborated by a reorg - the fixture every
// partitions-healed/prefork-deep-reorg variant below tweaks from. Indices:
// 0/1 = pre1 node-2, 2/3 = pre1 node-3, 4/5 = pre2 node-4, 6/7 = straddle1
// node-2, 8/9 = straddle1 node-3, 10/11 = straddle1 node-4; monitor 0-5 are
// their reorgs in the same order.
func baselineChaosAndMonitor() (chaos, monitor []migmon.Event) {
	chaos = []migmon.Event{
		ev(migmon.EvIsolate, "node-2", 1000), ev(migmon.EvHeal, "node-2", 1050),
		ev(migmon.EvIsolate, "node-3", 1000), ev(migmon.EvHeal, "node-3", 1050),
		ev(migmon.EvIsolate, "node-4", 2000), ev(migmon.EvHeal, "node-4", 2050),
		ev(migmon.EvIsolate, "node-2", testFork-50), ev(migmon.EvHeal, "node-2", testFork+60),
		ev(migmon.EvIsolate, "node-3", testFork-50), ev(migmon.EvHeal, "node-3", testFork+70),
		ev(migmon.EvIsolate, "node-4", testFork-50), ev(migmon.EvHeal, "node-4", testFork+80),
	}
	monitor = []migmon.Event{
		reorgEv("node-2", 1060, 5),
		reorgEv("node-3", 1060, 6),
		reorgEv("node-4", 2060, 6),
		reorgEv("node-2", testFork+65, 7),
		reorgEv("node-3", testFork+75, 8),
		reorgEv("node-4", testFork+85, 8),
	}
	return chaos, monitor
}

func withSchedule(t *testing.T, dump migsched.Dump, chaos []migmon.Event) []migmon.Event {
	t.Helper()
	return append([]migmon.Event{scheduleEvent(t, dump)}, chaos...)
}

// --- partitions-healed: schedule-derived expectations and per-class deadlines ----------

func TestCheckPartitionsHealedScheduleDrivenDeadlines(t *testing.T) {
	// Quiet is what tells a post-migration isolation from a stray one, and
	// the driver always publishes it.
	dump := migsched.Dump{Profile: "straddle-fixture", Fork: testFork, Anchor: 1, Ops: straddleTestOps(), Quiet: testFork + 210}

	t.Run("baseline: all four heal on time, fully corroborated, passes", func(t *testing.T) {
		chaos, monitor := baselineChaosAndMonitor()
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, dump, chaos), monitor: monitor}
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
	})

	// This is the case the old global T-300 rule failed by construction:
	// a straddle heals after the fork itself by design.
	t.Run("straddle heals after the fork but inside its own deadline: still passes", func(t *testing.T) {
		chaos, monitor := baselineChaosAndMonitor()
		chaos[7].Time = time.Unix(testFork+150, 0).UTC() // straddle heal (node-2), well after the fork
		monitor[3] = reorgEv("node-2", testFork+155, 8)
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, dump, chaos), monitor: monitor}
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass (straddle's deadline is Latest()+120s, not the fork), got %s: %s", r, evidence)
		}
	})

	t.Run("pre-fork op heals after its own deadline (the fork itself): fails", func(t *testing.T) {
		chaos, monitor := baselineChaosAndMonitor()
		chaos[1].Time = time.Unix(testFork+10, 0).UTC() // pre1 heal, past the fork
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, dump, chaos), monitor: monitor}
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail (pre-fork op healed past its deadline), got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "deadline") {
			t.Fatalf("evidence %q missing deadline reason", evidence)
		}
	})

	t.Run("healed but unmatched op is inconclusive, not fail (stochastic miss)", func(t *testing.T) {
		chaos, monitor := baselineChaosAndMonitor()
		monitor = monitor[:3] // drop straddle1's three reorgs: 6 healed, 3 corroborated
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, dump, chaos), monitor: monitor}
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictInconclusive {
			t.Fatalf("want inconclusive (6 healed, 3 corroborated), got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "straddle1") {
			t.Fatalf("evidence %q should name the unmatched op", evidence)
		}
	})

	t.Run("isolation not attributable to any admitted op fails", func(t *testing.T) {
		chaos, monitor := baselineChaosAndMonitor()
		// Inside the schedule's active period, so it is a partition
		// nobody scheduled - not the gate's post-migration window.
		chaos = append(chaos, ev(migmon.EvIsolate, "node-9", testFork-1000), ev(migmon.EvHeal, "node-9", testFork-950))
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, dump, chaos), monitor: monitor}
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail (unscheduled isolation), got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "not in the schedule") {
			t.Fatalf("evidence %q missing unscheduled reason", evidence)
		}
	})

	// The hold keeps a straddle victim isolated past End until it crosses; the
	// driver's "crossed" record re-states that isolation, it is not a new one
	// (the 2026-10-05 offline lap failed here with the record 66s past End).
	t.Run("straddle hold's crossed record past End is the same isolation", func(t *testing.T) {
		chaos, monitor := baselineChaosAndMonitor()
		crossed := ev(migmon.EvIsolate, "node-2", testFork+50+66)
		crossed.Detail = "crossed the fork on its own branch"
		chaos[7].Time = time.Unix(testFork+150, 0).UTC() // node-2's straddle heal after the hold
		chaos = append(chaos[:7], append([]migmon.Event{crossed}, chaos[7:]...)...)
		monitor[3] = reorgEv("node-2", testFork+155, 8)
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, dump, chaos), monitor: monitor}
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
	})

	t.Run("post-migration isolation after the quiet instant is noted, not failed", func(t *testing.T) {
		// The gate applies its own window once the schedule is finished;
		// it is deliberately absent from the pre-fork schedule, and the
		// boundary and orphan checks judge its convergence.
		chaos, monitor := baselineChaosAndMonitor()
		chaos = append(chaos,
			ev(migmon.EvIsolate, "node-3", testFork+400),
			ev(migmon.EvHeal, "node-3", testFork+560))
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, dump, chaos), monitor: monitor}
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "post-migration") {
			t.Fatalf("evidence %q does not record the post-migration isolation", evidence)
		}
	})

	t.Run("unhealed admitted op fails", func(t *testing.T) {
		chaos, monitor := baselineChaosAndMonitor()
		chaos = chaos[:len(chaos)-1] // drop node-4's heal
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, dump, chaos), monitor: monitor}
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail (never healed), got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "never healed") {
			t.Fatalf("evidence %q missing never-healed reason", evidence)
		}
	})

	t.Run("all admitted ops healed but fewer than a full run schedules is inconclusive", func(t *testing.T) {
		// A profile that only schedules the two pre-fork ops cannot produce
		// the full run's isolation count; that makes the evidence thin, not the run broken.
		two := migsched.Dump{Profile: "two", Fork: testFork, Anchor: 1, Quiet: testFork + 210,
			Ops: straddleTestOps()[:2]}
		chaos, monitor := baselineChaosAndMonitor()
		chaos = chaos[:6] // only the two pre-fork ops' windows
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, two, chaos), monitor: monitor}
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictInconclusive {
			t.Fatalf("want inconclusive (thin coverage), got %s: %s", r, evidence)
		}
	})

	t.Run("missing schedule record fails: the run's own schedule is mandatory input", func(t *testing.T) {
		chaos, monitor := baselineChaosAndMonitor()
		v := &verifier{T: uint64(testFork), chaos: chaos, monitor: monitor} // no schedule event
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail (no schedule record), got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "schedule") {
			t.Fatalf("evidence %q missing schedule reason", evidence)
		}
	})

	t.Run("skip-chaos short-circuits to pass even with no schedule", func(t *testing.T) {
		v := &verifier{T: uint64(testFork), skipChaos: true}
		r, evidence := v.checkPartitionsHealed(context.Background())
		if r != verdictPass || !strings.Contains(evidence, "skipped") {
			t.Fatalf("want skipped pass, got %s evidence=%q", r, evidence)
		}
	})
}

// --- prefork-deep-reorg: deep reorg, split out of partitions-healed's pass/fail -------------------------

func TestCheckPreForkDeepReorgDeepReorg(t *testing.T) {
	dump := migsched.Dump{Profile: "p", Fork: testFork, Ops: straddleTestOps()}

	t.Run("no isolation reaches depth 10: inconclusive, not fail", func(t *testing.T) {
		chaos, monitor := baselineChaosAndMonitor() // max depth 8
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, dump, chaos), monitor: monitor}
		r, evidence := v.checkPreForkDeepReorg(context.Background())
		if r != verdictInconclusive {
			t.Fatalf("want inconclusive, got %s: %s", r, evidence)
		}
	})

	t.Run("second victim of a deep pair reaches depth >= 10: passes, names it", func(t *testing.T) {
		chaos, monitor := baselineChaosAndMonitor()
		monitor[1] = reorgEv("node-3", 1065, 12) // pre1's second victim (node-3 of the [2,3] pair)
		v := &verifier{T: uint64(testFork), chaos: withSchedule(t, dump, chaos), monitor: monitor}
		r, evidence := v.checkPreForkDeepReorg(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "pre1") || !strings.Contains(evidence, "node-3") {
			t.Fatalf("evidence %q should name the deep op and its qualifying victim", evidence)
		}
	})

	t.Run("skip-chaos short-circuits to pass", func(t *testing.T) {
		v := &verifier{skipChaos: true}
		r, _ := v.checkPreForkDeepReorg(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s", r)
		}
	})
}

// --- straddle-rewind: the straddle actually happened ---------------------------------

var (
	testOldHash = "0x" + strings.Repeat("a", 64)
	testNewHash = "0x" + strings.Repeat("b", 64)
	zeroRoot    = "0x" + strings.Repeat("0", 64)
)

func istarReorgedEv(node string, height uint64, oldHash, newHash string, tm int64) migmon.Event {
	e := ev(migmon.EvIStarReorged, node, tm)
	e.Number = height
	e.Hash = newHash
	e.Detail = fmt.Sprintf("fork block %d %s was orphaned; height %d now holds %s", height, oldHash, height, newHash)
	return e
}

func TestCheckStraddleRewindStraddle(t *testing.T) {
	straddleOp := migsched.DumpOp{Name: "straddle1", Class: "straddle", Start: testFork - 50, End: testFork + 50, HoldUntil: testFork + 90, Victims: []int{2, 3, 4}, Mutual: true}
	nonStraddleOnly := migsched.Dump{Profile: "p", Fork: testFork, Ops: straddleTestOps()[:1]}
	withStraddle := migsched.Dump{Profile: "p", Fork: testFork, Ops: []migsched.DumpOp{straddleOp}}

	t.Run("no straddle admitted: inconclusive", func(t *testing.T) {
		v := &verifier{chaos: []migmon.Event{scheduleEvent(t, nonStraddleOnly)}}
		r, evidence := v.checkStraddleRewind(context.Background())
		if r != verdictInconclusive {
			t.Fatalf("want inconclusive, got %s: %s", r, evidence)
		}
	})

	t.Run("straddle op with no victims: fails", func(t *testing.T) {
		empty := migsched.Dump{Profile: "p", Fork: testFork, Ops: []migsched.DumpOp{
			{Name: "straddle1", Class: "straddle", Start: testFork - 50, End: testFork + 50, Mutual: true},
		}}
		v := &verifier{chaos: []migmon.Event{scheduleEvent(t, empty)}}
		r, evidence := v.checkStraddleRewind(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
	})

	t.Run("all three victims orphaned and rewound: passes, reports each depth", func(t *testing.T) {
		monitor := []migmon.Event{
			istarReorgedEv("node-2", 500, testOldHash, testNewHash, testFork+10),
			istarReorgedEv("node-3", 501, testOldHash, testNewHash, testFork+20),
			istarReorgedEv("node-4", 502, testOldHash, testNewHash, testFork+30),
			reorgEv("node-2", testFork+15, 5),
			reorgEv("node-3", testFork+25, 4),
			reorgEv("node-4", testFork+35, 6),
		}
		v := &verifier{chaos: []migmon.Event{scheduleEvent(t, withStraddle)}, monitor: monitor}
		r, evidence := v.checkStraddleRewind(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "2,3,4") || !strings.Contains(evidence, "5/4/6") {
			t.Fatalf("evidence %q missing per-victim names/depths", evidence)
		}
	})

	// A victim that still serves its orphaned branch has the depth walked from its
	// own chain data. The branch ends where the victim left it: heads it reached
	// afterwards are canonical ones, and counting up to them reports the whole
	// post-heal chain as a rewind.
	t.Run("orphan-serving victim: depth spans its island, not the chain it rejoined", func(t *testing.T) {
		const orphanHeight, ancestor, islandTip, laterHead = 500, 496, 503, 640
		reorgedAt := testFork + 10
		monitor := []migmon.Event{
			istarReorgedEv("node-2", orphanHeight, testOldHash, testNewHash, reorgedAt),
			istarReorgedEv("node-3", orphanHeight, testOldHash, testNewHash, reorgedAt),
			istarReorgedEv("node-4", orphanHeight, testOldHash, testNewHash, reorgedAt),
			headEv("el-2-geth-lighthouse", islandTip, reorgedAt-5),
			headEv("el-2-geth-lighthouse", laterHead, reorgedAt+30),
		}
		// The orphaned branch runs 500 (testOldHash) down to 497 and joins the
		// canonical chain at 496; canonical heights hold different hashes.
		branchHash := func(h int) string {
			if h == orphanHeight {
				return testOldHash
			}
			return fmt.Sprintf("0x%064x", h)
		}
		responses := map[string]json.RawMessage{}
		for h := orphanHeight; h > ancestor; h-- {
			responses[rpcKey("http://el2", "eth_getBlockByHash", branchHash(h), false)] = heightBlockJSON(h, branchHash(h), branchHash(h-1))
			responses[rpcKey("http://el2", "eth_getBlockByNumber", hexutil.EncodeUint64(uint64(h)), false)] = heightBlockJSON(h, testNewHash, testNewHash)
		}
		joinHash := branchHash(ancestor)
		responses[rpcKey("http://el2", "eth_getBlockByHash", joinHash, false)] = heightBlockJSON(ancestor, joinHash, testNewHash)
		responses[rpcKey("http://el2", "eth_getBlockByNumber", hexutil.EncodeUint64(ancestor), false)] = heightBlockJSON(ancestor, joinHash, testNewHash)

		v := &verifier{
			chaos:   []migmon.Event{scheduleEvent(t, withStraddle)},
			monitor: monitor,
			els:     []el{{name: "el-2-geth-lighthouse", url: "http://el2"}},
			fetch:   fakeFetcher(t, responses),
		}
		r, evidence := v.checkStraddleRewind(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
		// islandTip - ancestor = 7; counting to laterHead would claim 144.
		if !strings.Contains(evidence, "7/") {
			t.Fatalf("want victim 2 depth 7 from its island tip, got %q", evidence)
		}
	})

	t.Run("one victim's hold expired without crossing: inconclusive naming it", func(t *testing.T) {
		monitor := []migmon.Event{
			istarReorgedEv("node-2", 500, testOldHash, testNewHash, testFork+10),
			istarReorgedEv("node-3", 501, testOldHash, testNewHash, testFork+20),
			reorgEv("node-2", testFork+15, 5),
			reorgEv("node-3", testFork+25, 4),
		}
		chaos := []migmon.Event{
			scheduleEvent(t, withStraddle),
			{Kind: migmon.EvHeal, Node: "node-4", Time: time.Unix(testFork+90, 0).UTC(),
				Detail: "window closed; never crossed the fork on its own branch"},
		}
		v := &verifier{chaos: chaos, monitor: monitor}
		r, evidence := v.checkStraddleRewind(context.Background())
		if r != verdictInconclusive {
			t.Fatalf("want inconclusive, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "victim 4") {
			t.Fatalf("evidence %q should name victim 4", evidence)
		}
	})

	t.Run("one victim kept its own fork block: fails naming it", func(t *testing.T) {
		monitor := []migmon.Event{
			istarReorgedEv("node-2", 500, testOldHash, testNewHash, testFork+10),
			istarReorgedEv("node-3", 501, testOldHash, testNewHash, testFork+20),
			reorgEv("node-2", testFork+15, 5),
			reorgEv("node-3", testFork+25, 4),
		}
		chaos := []migmon.Event{
			scheduleEvent(t, withStraddle),
			{Kind: migmon.EvHeal, Node: "node-4", Time: time.Unix(testFork+90, 0).UTC(), Detail: "window closed"},
		}
		v := &verifier{chaos: chaos, monitor: monitor}
		r, evidence := v.checkStraddleRewind(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "victim 4") {
			t.Fatalf("evidence %q should name victim 4", evidence)
		}
	})
	t.Run("anchor rewound across I*: fails naming the anchor even though victims crossed", func(t *testing.T) {
		anchored := migsched.Dump{Profile: "p", Fork: testFork, Anchor: 1, Ops: []migsched.DumpOp{straddleOp}}
		monitor := []migmon.Event{
			istarReorgedEv("node-1", 500, testOldHash, testNewHash, testFork+5),
			istarReorgedEv("node-2", 500, testOldHash, testNewHash, testFork+10),
			istarReorgedEv("node-3", 501, testOldHash, testNewHash, testFork+20),
			istarReorgedEv("node-4", 502, testOldHash, testNewHash, testFork+30),
		}
		v := &verifier{chaos: []migmon.Event{scheduleEvent(t, anchored)}, monitor: monitor}
		r, evidence := v.checkStraddleRewind(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "anchor node 1 rewound") {
			t.Fatalf("evidence %q should name the anchor", evidence)
		}
	})

	t.Run("straddle victim never applied: fails naming the op", func(t *testing.T) {
		chaos := []migmon.Event{
			scheduleEvent(t, withStraddle),
			{Kind: migmon.EvSkip, Node: "node-3", Time: time.Unix(testFork+50, 0).UTC(), Detail: "never applied: straddle1"},
		}
		v := &verifier{chaos: chaos}
		r, evidence := v.checkStraddleRewind(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "never applied") {
			t.Fatalf("evidence %q should say never applied", evidence)
		}
	})

	t.Run("one victim unreachable during the hold: inconclusive naming it", func(t *testing.T) {
		monitor := []migmon.Event{
			istarReorgedEv("node-2", 500, testOldHash, testNewHash, testFork+10),
			istarReorgedEv("node-3", 501, testOldHash, testNewHash, testFork+20),
			reorgEv("node-2", testFork+15, 5),
			reorgEv("node-3", testFork+25, 4),
		}
		chaos := []migmon.Event{
			scheduleEvent(t, withStraddle),
			{Kind: migmon.EvHeal, Node: "node-4", Time: time.Unix(testFork+90, 0).UTC(),
				Detail: "window closed; unreachable during the hold"},
		}
		v := &verifier{chaos: chaos, monitor: monitor}
		r, evidence := v.checkStraddleRewind(context.Background())
		if r != verdictInconclusive {
			t.Fatalf("want inconclusive, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "victim 4 was unreachable during the hold") {
			t.Fatalf("evidence %q should name victim 4 as unreachable", evidence)
		}
	})

	t.Run("skip-chaos short-circuits to pass", func(t *testing.T) {
		v := &verifier{skipChaos: true}
		r, _ := v.checkStraddleRewind(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s", r)
		}
	})
}

// --- forkblock-convergence: boundary convergence -------------------------------------------

func TestCheckForkBlockConvergenceBoundaryConvergence(t *testing.T) {
	hashA := "0x" + strings.Repeat("a", 64)
	hashB := "0x" + strings.Repeat("b", 64)
	hashC := "0x" + strings.Repeat("c", 64)
	els := []el{{name: "el1", url: "http://el1"}, {name: "el2", url: "http://el2"}}

	finalRecords := []migmon.Event{
		{Kind: migmon.EvIStarFinal, Node: "el1", Number: 500, Hash: hashA, Time: time.Unix(1000, 0)},
		{Kind: migmon.EvIStarFinal, Node: "el2", Number: 500, Hash: hashA, Time: time.Unix(1000, 0)},
	}
	provisionalDiversity := []migmon.Event{
		{Kind: migmon.EvIStar, Node: "el1", Hash: hashB, Time: time.Unix(500, 0)},
		{Kind: migmon.EvIStar, Node: "el2", Hash: hashC, Time: time.Unix(500, 0)},
	}
	agreeingFetch := fakeFetcher(t, map[string]json.RawMessage{
		rpcKey("http://el1", "eth_getBlockByNumber", "0x1f4", false): blockJSON(hashA, zeroRoot),
		rpcKey("http://el2", "eth_getBlockByNumber", "0x1f4", false): blockJSON(hashA, zeroRoot),
	})

	t.Run("agreement, no no-convergence, >=2 provisional hashes: passes", func(t *testing.T) {
		monitor := append(append([]migmon.Event{}, finalRecords...), provisionalDiversity...)
		v := &verifier{els: els, monitor: monitor, fetch: agreeingFetch}
		r, evidence := v.checkForkBlockConvergence(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
	})

	t.Run("node disagrees with the final fork block: fails", func(t *testing.T) {
		monitor := append(append([]migmon.Event{}, finalRecords...), provisionalDiversity...)
		fetch := fakeFetcher(t, map[string]json.RawMessage{
			rpcKey("http://el1", "eth_getBlockByNumber", "0x1f4", false): blockJSON(hashA, zeroRoot),
			rpcKey("http://el2", "eth_getBlockByNumber", "0x1f4", false): blockJSON(hashB, zeroRoot),
		})
		v := &verifier{els: els, monitor: monitor, fetch: fetch}
		r, evidence := v.checkForkBlockConvergence(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
	})

	t.Run("unwaived no-convergence critical: fails", func(t *testing.T) {
		monitor := append(append([]migmon.Event{}, finalRecords...), provisionalDiversity...)
		crit := ev(migmon.EvCritical, "el1", 99999)
		crit.Finding = migmon.FindingNoConvergence
		monitor = append(monitor, crit)
		v := &verifier{els: els, monitor: monitor, fetch: agreeingFetch}
		r, evidence := v.checkForkBlockConvergence(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "no-convergence") {
			t.Fatalf("evidence %q missing no-convergence reason", evidence)
		}
	})

	t.Run("no-convergence waived inside a chaos window does not fail on that alone", func(t *testing.T) {
		monitor := append(append([]migmon.Event{}, finalRecords...), provisionalDiversity...)
		crit := ev(migmon.EvCritical, "el1", 1500)
		crit.Finding = migmon.FindingNoConvergence
		monitor = append(monitor, crit)
		chaos := []migmon.Event{ev(migmon.EvIsolate, "el1", 1400), ev(migmon.EvHeal, "el1", 1600)}
		v := &verifier{els: els, monitor: monitor, chaos: chaos, fetch: agreeingFetch}
		r, evidence := v.checkForkBlockConvergence(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass (no-convergence waived by chaos window), got %s: %s", r, evidence)
		}
	})

	t.Run("fewer than 2 distinct provisional hashes: inconclusive", func(t *testing.T) {
		v := &verifier{els: els, monitor: finalRecords, fetch: agreeingFetch}
		r, evidence := v.checkForkBlockConvergence(context.Background())
		if r != verdictInconclusive {
			t.Fatalf("want inconclusive, got %s: %s", r, evidence)
		}
	})

	t.Run("no istar record observed at all: fails", func(t *testing.T) {
		v := &verifier{els: els}
		r, evidence := v.checkForkBlockConvergence(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
	})
}

// --- orphan-gone: the orphaned branch is actually gone ---------------------------

func TestCheckOrphanGoneOrphanedBranchGone(t *testing.T) {
	els := []el{{name: "el1", url: "http://el1"}, {name: "el2", url: "http://el2"}}
	orphanHash := testOldHash
	monitor := []migmon.Event{istarReorgedEv("node-4", 500, orphanHash, testNewHash, testFork+10)}

	t.Run("no orphaned block identified: inconclusive", func(t *testing.T) {
		v := &verifier{els: els}
		r, evidence := v.checkOrphanGone(context.Background())
		if r != verdictInconclusive {
			t.Fatalf("want inconclusive, got %s: %s", r, evidence)
		}
	})

	// canonicalAt stubs each node's canonical block at the orphan's height (500 = 0x1f4);
	// a JSON null is a node with no block there.
	canonicalAt := func(t *testing.T, el1, el2 json.RawMessage) fetcher {
		return fakeFetcher(t, map[string]json.RawMessage{
			rpcKey("http://el1", "eth_getBlockByNumber", "0x1f4", false): el1,
			rpcKey("http://el2", "eth_getBlockByNumber", "0x1f4", false): el2,
		})
	}
	superseding := blockJSON(testNewHash, zeroRoot)

	t.Run("every node's canonical block at the height supersedes the orphan: passes", func(t *testing.T) {
		v := &verifier{els: els, monitor: monitor, fetch: canonicalAt(t, superseding, superseding)}
		r, evidence := v.checkOrphanGone(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
	})

	t.Run("orphan still served as canonical: fails", func(t *testing.T) {
		v := &verifier{els: els, monitor: monitor, fetch: canonicalAt(t, blockJSON(orphanHash, zeroRoot), superseding)}
		r, evidence := v.checkOrphanGone(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "el1 still serves orphaned block") {
			t.Fatalf("evidence %q should name el1 serving the orphan as canonical", evidence)
		}
	})

	// A node that lost its chain answers null for every hash. forkblock-convergence fails it
	// for having no block at the fork height, so orphan-gone must not count it as proof.
	t.Run("a node with no block at the orphan's height cannot confirm it gone: fails", func(t *testing.T) {
		v := &verifier{els: els, monitor: monitor, fetch: canonicalAt(t, superseding, json.RawMessage("null"))}
		r, evidence := v.checkOrphanGone(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "el2 cannot confirm orphan") {
			t.Fatalf("evidence %q should name el2 as unable to confirm", evidence)
		}
	})

	// Each node is judged on its own chain: el1 having moved on says nothing about el2.
	t.Run("one node moved on, another still serves the orphan: fails on that node", func(t *testing.T) {
		v := &verifier{els: els, monitor: monitor, fetch: canonicalAt(t, superseding, blockJSON(orphanHash, zeroRoot))}
		r, evidence := v.checkOrphanGone(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "el2 still serves orphaned block") || strings.Contains(evidence, "el1") {
			t.Fatalf("evidence %q should name el2 only", evidence)
		}
	})
}

// --- per-client reorg log registry ---------------------------------------

func TestLogReorgMatchesExtractsDropAncestorAndTime(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "el-7-geth-lighthouse.log")
	writeFile(t, logPath, "INFO [09-07|08:56:31.211] Chain reorg detected number=39 hash=6e845d..6e71d0 drop=11 dropfrom=3dc2e1..8b760b add=12\n")
	ref := time.Date(2026, 9, 7, 0, 0, 0, 0, time.UTC)
	matches := logReorgMatches(logPath, clientLogPatterns["geth"], ref)
	if len(matches) != 1 {
		t.Fatalf("want 1 match, got %d", len(matches))
	}
	// number= is the common-ancestor height geth logs after walking both chains back.
	if matches[0].drop != 11 || matches[0].ancestor != 39 {
		t.Fatalf("want drop=11 ancestor=39, got %+v", matches[0])
	}
	if want := time.Date(2026, 9, 7, 8, 56, 31, 0, time.UTC); !matches[0].at.Equal(want) {
		t.Fatalf("want stamp %s, got %s", want, matches[0].at)
	}
}

// erigon logs the abandoned head and the unwind point instead of a length; the
// dropped branch is their difference and the unwind point is the ancestor.
func TestLogReorgMatchesDerivesDepthFromUnwindPoints(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "el-2-erigon-lighthouse.log")
	writeFile(t, logPath,
		"[INFO] [09-07|08:56:31.211] [4/8 Execution] Unwind Execution from=245 to=238\n"+
			// An unwind to the head itself drops nothing and is not reorg evidence.
			"[INFO] [09-07|08:57:01.000] [4/8 Execution] Unwind Execution from=250 to=250\n")
	ref := time.Date(2026, 9, 7, 0, 0, 0, 0, time.UTC)
	matches := logReorgMatches(logPath, clientLogPatterns["erigon"], ref)
	if len(matches) != 1 {
		t.Fatalf("want 1 match, got %d: %+v", len(matches), matches)
	}
	if matches[0].drop != 7 || matches[0].ancestor != 238 {
		t.Fatalf("want drop=7 ancestor=238, got %+v", matches[0])
	}
	if want := time.Date(2026, 9, 7, 8, 56, 31, 0, time.UTC); !matches[0].at.Equal(want) {
		t.Fatalf("want stamp %s, got %s", want, matches[0].at)
	}
}

// A reorg line logged outside the window is not evidence for that window: a
// stale deep-partition line must not vouch for a later straddle.
func TestMatchReorgIgnoresLogLinesOutsideWindow(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "el-2-geth-lighthouse.log"),
		"INFO [09-07|08:30:00.000] Chain reorg detected number=78 drop=16 add=1\n"+
			"INFO [09-07|08:57:00.000] Chain reorg detected number=250 drop=9 add=1\n")
	from := time.Date(2026, 9, 7, 8, 53, 0, 0, time.UTC)
	w := chaosWindow{node: "node-2", from: from, to: from.Add(5 * time.Minute), healed: true}
	got := (&verifier{logsDir: dir}).matchReorg(w)
	if !got.matched || got.depth != 9 || got.ancestor != 250 {
		t.Fatalf("want the in-window drop=9 line, got %+v", got)
	}
}

func TestMatchReorgUnknownClientDegrades(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "el-5-nethermind-lighthouse.log"), "some unrelated line\n")
	w := chaosWindow{node: "node-5", from: time.Unix(1000, 0), to: time.Unix(1100, 0), healed: true}
	v := &verifier{logsDir: dir}
	got := v.matchReorg(w)
	if got.matched {
		t.Fatalf("want unmatched (no monitor event, unregistered client), got %+v", got)
	}
	if !got.degraded {
		t.Fatalf("want degraded=true for a client with no registered log pattern")
	}
	if !strings.Contains(got.String(), "monitor-events-only") {
		t.Fatalf("evidence %q must say it degraded to monitor-events-only", got.String())
	}
}

func TestMatchReorgRegisteredClientNoMatchIsNotDegraded(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "el-6-geth-lighthouse.log"), "no reorg here\n")
	w := chaosWindow{node: "node-6", from: time.Unix(1000, 0), to: time.Unix(1100, 0), healed: true}
	v := &verifier{logsDir: dir}
	got := v.matchReorg(w)
	if got.matched {
		t.Fatalf("want unmatched, got %+v", got)
	}
	if got.degraded {
		t.Fatalf("want NOT degraded: geth has a registered pattern, it just didn't match this log")
	}
}

// --- Run(): exit-code and inconclusive-trailer semantics ------------------

func sampleEvent(tm int64, roots map[string]string) migmon.Event {
	e := ev(migmon.EvSample, "", tm)
	e.Roots = roots
	return e
}

// Differing non-null roots in one sample are NOT a mismatch by
// themselves: partitions put nodes on different canonical chains at the
// sampled height, and the monitor - which groups by canonical hash -
// emits hash-split warns for those (observed live). The root-mismatch critical is the
// mismatch authority; a split-shaped sample must not fail shadow-samples.
func TestCheckShadowSamplesSplitShapedSampleIsNotAMismatch(t *testing.T) {
	els := []el{{name: "el1"}, {name: "el2"}}
	var events []migmon.Event
	for i := range 55 {
		events = append(events, sampleEvent(int64(i), map[string]string{"el1": "0xroot", "el2": "0xroot"}))
	}
	events = append(events, sampleEvent(9999, map[string]string{"el1": "0xaaa", "el2": "0xbbb"}))

	v := &verifier{els: els, monitor: events, skipChaos: true}
	pass, evidence := v.checkShadowSamples(context.Background())
	if pass != verdictPass {
		t.Fatalf("split-shaped sample failed shadow-samples, want pass with root-mismatch as the only mismatch authority: %s", evidence)
	}
}

func TestCheckShadowSamplesRootMismatchNeverWaived(t *testing.T) {
	els := []el{{name: "el1"}, {name: "el2"}}
	var events []migmon.Event
	for i := range 55 {
		events = append(events, sampleEvent(int64(i)+20, map[string]string{"el1": "0xroot", "el2": "0xroot"}))
	}
	crit := ev(migmon.EvCritical, "el1", 10)
	crit.Finding = migmon.FindingRootMismatch
	events = append(events, crit)

	chaos := []migmon.Event{ev(migmon.EvIsolate, "el1", 5), ev(migmon.EvHeal, "el1", 15)} // covers t=10
	v := &verifier{els: els, monitor: events, chaos: chaos}
	pass, evidence := v.checkShadowSamples(context.Background())
	if pass == verdictPass {
		t.Fatalf("root-mismatch critical must never be waived, got pass")
	}
	if !strings.Contains(evidence, "root-mismatch") {
		t.Fatalf("evidence %q missing root-mismatch reason", evidence)
	}
}

func TestCheckShadowSamplesOutsideWindowCounting(t *testing.T) {
	els := []el{{name: "el1"}, {name: "el2"}}
	window := []migmon.Event{ev(migmon.EvIsolate, "el1", 1000), ev(migmon.EvHeal, "el1", 2000)}
	// covered range with 30s slop is [970, 2030].

	buildSamples := func(insideCount, outsideCount int) []migmon.Event {
		var events []migmon.Event
		for range insideCount {
			events = append(events, sampleEvent(1500, map[string]string{"el1": "0xroot", "el2": "0xroot"}))
		}
		for i := range outsideCount {
			events = append(events, sampleEvent(5000+int64(i), map[string]string{"el1": "0xroot", "el2": "0xroot"}))
		}
		return events
	}

	t.Run("exactly ten outside passes", func(t *testing.T) {
		v := &verifier{els: els, monitor: buildSamples(40, 10), chaos: window}
		pass, evidence := v.checkShadowSamples(context.Background())
		if pass != verdictPass {
			t.Fatalf("want pass, got fail: %s", evidence)
		}
	})

	t.Run("nine outside fails though total good meets floor", func(t *testing.T) {
		v := &verifier{els: els, monitor: buildSamples(41, 9), chaos: window}
		pass, evidence := v.checkShadowSamples(context.Background())
		if pass == verdictPass {
			t.Fatalf("want fail (only 9 outside), got pass")
		}
		if !strings.Contains(evidence, "outside chaos windows") {
			t.Fatalf("evidence %q missing outside-window reason", evidence)
		}
	})

	t.Run("slop boundary: from-30 covered, from-31 not; to+30 covered, to+31 not", func(t *testing.T) {
		w := chaosWindow{node: "el1", from: time.Unix(1000, 0), to: time.Unix(2000, 0), healed: true}
		const slop = 30 * time.Second
		cases := []struct {
			t    int64
			want bool
		}{
			{970, true}, {969, false}, {2030, true}, {2031, false},
		}
		for _, c := range cases {
			got := w.covers("el1", time.Unix(c.t, 0), slop)
			if got != c.want {
				t.Errorf("covers(t=%d) = %v, want %v", c.t, got, c.want)
			}
		}
	})
}

// --- genesis-pins: pins pending logic ---------------------------------------------

// heightBlockJSON is blockJSON for a block that has to sit at a known height.
func heightBlockJSON(number int, hash, parent string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"number":%q,"hash":%q,"parentHash":%q,"stateRoot":%q,"timestamp":"0x0"}`,
		hexutil.EncodeUint64(uint64(number)), hash, parent, testNewHash))
}

func headEv(node string, number uint64, tm int64) migmon.Event {
	e := ev(migmon.EvHead, node, tm)
	e.Number = number
	return e
}

func blockJSON(hash, root string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"number":"0x0","hash":%q,"stateRoot":%q,"timestamp":"0x0"}`, hash, root))
}

func TestBackwalkIStar(t *testing.T) {
	// A 100-block chain where timestamp == number*10; T=505 falls strictly
	// between block 50 (500) and block 51 (510), so I*=51.
	responses := map[string]json.RawMessage{
		rpcKey("http://el1", "eth_getBlockByNumber", "latest", false): json.RawMessage(`{"number":"0x64","hash":"0x0000000000000000000000000000000000000000000000000000000000000000","stateRoot":"0x0000000000000000000000000000000000000000000000000000000000000000","timestamp":"0x3e8"}`),
	}
	fetch := func(ctx context.Context, url, method string, out any, params ...any) error {
		if method == "eth_getBlockByNumber" && params[0] != "latest" {
			n := parseHexUintForTest(t, params[0].(string))
			raw := json.RawMessage(fmt.Sprintf(`{"number":%q,"hash":"0x0000000000000000000000000000000000000000000000000000000000000000","stateRoot":"0x0000000000000000000000000000000000000000000000000000000000000000","timestamp":%q}`,
				fmt.Sprintf("0x%x", n), fmt.Sprintf("0x%x", n*10)))
			return json.Unmarshal(raw, out)
		}
		raw, ok := responses[rpcKey(url, method, params...)]
		if !ok {
			t.Fatalf("no stub for %s", rpcKey(url, method, params...))
		}
		return json.Unmarshal(raw, out)
	}
	v := &verifier{T: 505, fetch: fetch}
	got, err := v.backwalkIStar(context.Background(), el{name: "el1", url: "http://el1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != 51 {
		t.Fatalf("I*=%d, want 51", got)
	}
}

func parseHexUintForTest(t *testing.T, s string) uint64 {
	t.Helper()
	var n uint64
	if _, err := fmt.Sscanf(s, "0x%x", &n); err != nil {
		t.Fatalf("bad hex %q: %v", s, err)
	}
	return n
}

func TestCheckLapManifestRequested(t *testing.T) {
	dir := t.TempDir()
	dump := migsched.Dump{Profile: "p", Fork: testFork}
	scheduleRaw, err := json.Marshal(dump)
	if err != nil {
		t.Fatal(err)
	}
	chaos := []migmon.Event{{Kind: migmon.EvSchedule, Time: time.Unix(0, 0).UTC(), Raw: scheduleRaw}}

	writeManifest := func(t *testing.T, requested []string) string {
		t.Helper()
		m := struct {
			Profile   string `json:"profile"`
			Scenarios []struct {
				Name    string `json:"name"`
				Outcome string `json:"outcome"`
			} `json:"scenarios"`
			Requested []string `json:"requested"`
		}{Profile: "p", Requested: requested}
		for _, n := range []string{"a", "b", "c", "d", "e"} {
			m.Scenarios = append(m.Scenarios, struct {
				Name    string `json:"name"`
				Outcome string `json:"outcome"`
			}{Name: n, Outcome: "ok"})
		}
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, t.Name()+".json")
		writeFile(t, path, string(raw))
		return path
	}

	t.Run("requested scenario missing its recorded outcome: fails naming it", func(t *testing.T) {
		path := writeManifest(t, []string{"a", "b", "c", "d", "e", "f"})
		manifest, err := loadManifest(path)
		if err != nil {
			t.Fatal(err)
		}
		v := &verifier{manifestPath: path, manifest: manifest, chaos: chaos}
		r, evidence := v.checkLapManifest(context.Background())
		if r != verdictFail {
			t.Fatalf("want fail, got %s: %s", r, evidence)
		}
		if !strings.Contains(evidence, "requested scenario f has no recorded outcome") {
			t.Fatalf("evidence %q should name scenario f", evidence)
		}
	})

	t.Run("empty requested: no comparison, older manifests unaffected", func(t *testing.T) {
		path := writeManifest(t, nil)
		manifest, err := loadManifest(path)
		if err != nil {
			t.Fatal(err)
		}
		v := &verifier{manifestPath: path, manifest: manifest, chaos: chaos}
		r, evidence := v.checkLapManifest(context.Background())
		if r != verdictPass {
			t.Fatalf("want pass, got %s: %s", r, evidence)
		}
	})
}

// pbtchaos's "inconclusive" means the condition was never created (lap 4 on 2026-10-05:
// the erigon island drew no proposer slot in 2 minutes; a peer count dipped after a heal).
// That is untested, not failed; a "finding" still fails the lap.
func TestCheckLapManifestScenarioOutcomes(t *testing.T) {
	dump := migsched.Dump{Profile: "p", Fork: testFork}
	scheduleRaw, err := json.Marshal(dump)
	if err != nil {
		t.Fatal(err)
	}
	chaos := []migmon.Event{{Kind: migmon.EvSchedule, Time: time.Unix(0, 0).UTC(), Raw: scheduleRaw}}
	judge := func(t *testing.T, second string) (verdict, string) {
		path := filepath.Join(t.TempDir(), "manifest.json")
		writeFile(t, path, `{"profile":"p","scenarios":[{"name":"a","outcome":"ok"},{"name":"b","outcome":"`+second+`"}]}`)
		manifest, err := loadManifest(path)
		if err != nil {
			t.Fatal(err)
		}
		return (&verifier{manifestPath: path, manifest: manifest, chaos: chaos}).checkLapManifest(context.Background())
	}
	if r, evidence := judge(t, "inconclusive"); r != verdictInconclusive || !strings.Contains(evidence, "1 scenario(s) completed ok") {
		t.Fatalf("inconclusive scenario: want inconclusive counting 1 ok, got %s: %s", r, evidence)
	}
	if r, evidence := judge(t, "finding"); r != verdictFail {
		t.Fatalf("finding: want fail, got %s: %s", r, evidence)
	}
}

func injectEv(t *testing.T, inj migmon.Injection) migmon.Event {
	t.Helper()
	raw, err := json.Marshal(inj)
	if err != nil {
		t.Fatal(err)
	}
	return migmon.Event{Kind: migmon.EvInject, Node: inj.Side, Raw: raw}
}

// A victim tx the island had not mined before the heal can still be salvaged
// onto the canonical chain later and overwrite the majority's slot. Its record
// then has no island block, and its receipt alone is what excuses the overwrite.
func TestCheckInjectedStateLateSalvageExcusesMajorityOverwrite(t *testing.T) {
	els := []el{{name: "el1", url: "http://el1"}, {name: "el2", url: "http://el2"}}
	const contract, slot = "0xc0ffee", "0x01"
	const majorityVal, victimVal = "0xbb", "0xaa"
	majority := migmon.Injection{Contract: contract, Slot: slot, Value: majorityVal, Side: "majority", TxHash: "0xm"}
	victim := migmon.Injection{Contract: contract, Slot: slot, Value: victimVal, Side: "victim", TxHash: "0xv"} // no IslandBlock
	fetch := fakeFetcher(t, map[string]json.RawMessage{
		rpcKey("http://el1", "eth_getStorageAt", contract, slot, "latest"): json.RawMessage(`"` + victimVal + `"`),
		rpcKey("http://el2", "eth_getStorageAt", contract, slot, "latest"): json.RawMessage(`"` + victimVal + `"`),
		rpcKey("http://el1", "eth_getTransactionReceipt", "0xv"):           json.RawMessage(`{"blockHash":"0xlater"}`),
	})

	v := &verifier{els: els, fetch: fetch, chaos: []migmon.Event{injectEv(t, majority), injectEv(t, victim)}}
	if r, evidence := v.checkInjectedState(context.Background()); r != verdictPass || !strings.Contains(evidence, "1 salvaged") {
		t.Fatalf("want pass with 1 salvaged, got %s: %s", r, evidence)
	}

	// Without the victim's record there is nothing to explain the overwrite.
	v = &verifier{els: els, fetch: fetch, chaos: []migmon.Event{injectEv(t, majority)}}
	if r, evidence := v.checkInjectedState(context.Background()); r != verdictFail || !strings.Contains(evidence, "want majority value") {
		t.Fatalf("want fail on the unexplained overwrite, got %s: %s", r, evidence)
	}
}

// progressEv carries a client's migration progress as the monitor records it.
func progressEv(t *testing.T, node string, tm int64, p migmon.MigrationProgress) migmon.Event {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	e := ev(migmon.EvProgress, node, tm)
	e.Raw = raw
	return e
}

// Only a client whose registry entry says it retires the other tree may be
// failed for still holding a shadow root after done. Erigon keeps folding both
// commitment domains by design, so the same payload is a regression for geth
// and a reported difference for erigon.
func TestCheckCompletionRetirementIsJudgedPerClientContract(t *testing.T) {
	const fork = testFork
	doneWithShadow := migmon.MigrationProgress{
		Phase:  migmon.PhaseDone,
		Binary: &migmon.DirectionProgress{Phase: migmon.DirParked, ShadowRoot: testNewHash},
	}
	for _, tc := range []struct {
		node string
		want verdict
	}{
		{"el-1-geth-lighthouse", verdictFail},
		{"el-2-erigon-lighthouse", verdictPass},
	} {
		v := &verifier{T: uint64(fork), monitor: []migmon.Event{
			{Kind: migmon.EvIStarFinal, Node: tc.node, Number: 500, Time: time.Unix(fork+10, 0)},
			progressEv(t, tc.node, fork+20, migmon.MigrationProgress{Phase: migmon.PhaseDone}),
			progressEv(t, tc.node, fork+30, doneWithShadow),
		}}
		r, evidence := v.checkCompletion(context.Background())
		if r != tc.want {
			t.Fatalf("%s: want %s, got %s: %s", tc.node, tc.want, r, evidence)
		}
		if tc.want == verdictPass && !strings.Contains(evidence, "retirement unjudged") {
			t.Fatalf("%s: a non-retiring client's evidence must say so, got %q", tc.node, evidence)
		}
	}
}

// With no client declaring a window-log contract nothing is read, and a pass
// would claim a property no client was checked against.
func TestCheckNoConfiguredWindowUnjudgedIsInconclusive(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "el-2-erigon-lighthouse.log"), "[INFO] [09-07|08:56:31.211] nothing to see\n")
	v := &verifier{logsDir: dir, els: []el{{name: "el-2-erigon-lighthouse", url: "http://el2"}}}
	if r, evidence := v.checkNoConfiguredWindow(context.Background()); r != verdictInconclusive {
		t.Fatalf("want inconclusive with no contract to check, got %s: %s", r, evidence)
	}

	// A geth node in the same run gives the check teeth again.
	writeFile(t, filepath.Join(dir, "el-1-geth-lighthouse.log"), "[INFO] [09-07|08:56:31.211] nothing to see\n")
	v.els = append(v.els, el{name: "el-1-geth-lighthouse", url: "http://el1"})
	if r, evidence := v.checkNoConfiguredWindow(context.Background()); r != verdictPass {
		t.Fatalf("want pass once a client declares the contract, got %s: %s", r, evidence)
	}
}

// A besu line carries its own full timestamp instead of geth's bracketed one.
// An unreadable stamp leaves the line unplaceable, so it would be dropped as
// evidence for the window it belongs to.
func TestLogReorgMatchesReadsBesuStamps(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "el-4-besu-lighthouse.log")
	// Besu colours its output; the stamp arrives behind ANSI escapes.
	writeFile(t, logPath,
		"\x1b[m\x1b[2m2026-09-13 08:56:31.211+0000\x1b[m\x1b[2m | \x1b[mvert.x-worker-thread-0 | WARN  | "+
			"DefaultBlockchain | Chain Reorganization +3 new / -2 old\n")
	ref := time.Date(2026, 9, 13, 0, 0, 0, 0, time.UTC)
	matches := logReorgMatches(logPath, clientLogPatterns["besu"], ref)
	if len(matches) != 1 {
		t.Fatalf("want 1 match, got %d", len(matches))
	}
	// The old chain is the branch that was dropped; the new one replaced it.
	if matches[0].drop != 2 {
		t.Fatalf("want drop=2, got %+v", matches[0])
	}
	if want := time.Date(2026, 9, 13, 8, 56, 31, 0, time.UTC); !matches[0].at.Equal(want) {
		t.Fatalf("want stamp %s, got %s", want, matches[0].at)
	}
}

// A client that cannot answer the shadow-root RPC never agrees with anyone, so
// counting it would fail every lap it takes part in; with fewer than two
// clients that can answer there is nothing to cross-check at all.
func TestCheckShadowSamplesCountsOnlyReportingClients(t *testing.T) {
	// every client of the profiles answers it now, so the opaque one is registered here
	migmon.Registry["opaque"] = migmon.ClientSpec{Introspects: false}
	t.Cleanup(func() { delete(migmon.Registry, "opaque") })
	els := []el{
		{name: "el-1-geth-lighthouse"}, {name: "el-2-geth-lighthouse"},
		{name: "el-3-besu-lighthouse"}, {name: "el-4-opaque-lighthouse"},
	}
	root := testNewHash
	var monitor []migmon.Event
	for i := range 12 {
		e := ev(migmon.EvSample, "", testFork-int64(600-i))
		e.Number = uint64(100 + i)
		e.Roots = map[string]string{
			"el-1-geth-lighthouse": root, "el-2-geth-lighthouse": root,
			"el-3-besu-lighthouse": root, "el-4-opaque-lighthouse": "",
		}
		monitor = append(monitor, e)
	}
	v := &verifier{els: els, monitor: monitor, skipChaos: true, smoke: true}
	if r, evidence := v.checkShadowSamples(context.Background()); r != verdictPass {
		t.Fatalf("three agreeing reporters and one opaque client: want pass, got %s: %s", r, evidence)
	}

	// One geth beside the opaque client: agreement with nobody is not evidence.
	v.els = []el{{name: "el-1-geth-lighthouse"}, {name: "el-4-opaque-lighthouse"}}
	if r, evidence := v.checkShadowSamples(context.Background()); r != verdictInconclusive {
		t.Fatalf("one reporter: want inconclusive, got %s: %s", r, evidence)
	}
}
