package main

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

// advance feeds n rounds where every client except the frozen ones gains a block.
func advance(t *headTracker, rounds int, clients []string, frozen map[string]bool, start uint64) uint64 {
	h := start
	for i := 0; i < rounds; i++ {
		h++
		sample := map[string]uint64{}
		for _, c := range clients {
			if frozen[c] {
				sample[c] = start
				continue
			}
			sample[c] = h
		}
		t.observe(sample)
	}
	return h
}

func TestFrozenClientIsDetectedAfterWedgeTicks(t *testing.T) {
	clients := []string{"el-1", "el-2", "el-3", "el-4"}
	tr := newHeadTracker()
	// wedgeTicks+1 rounds: the first sample is only a baseline, so it yields wedgeTicks stalls.
	advance(tr, wedgeTicks+1, clients, map[string]bool{"el-3": true}, 100)

	got := tr.frozen()
	if want := []string{"el-3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("frozen() = %v, want %v", got, want)
	}
}

func TestFrozenNeedsEnoughRounds(t *testing.T) {
	clients := []string{"el-1", "el-2"}
	tr := newHeadTracker()
	// One round short: the first sample only establishes a baseline, so a client cannot be
	// called wedged this early without making the detector trigger-happy on propagation lag.
	advance(tr, wedgeTicks, clients, map[string]bool{"el-2": true}, 50)
	if got := tr.frozen(); len(got) != 0 {
		t.Fatalf("frozen() = %v, want none before wedgeTicks rounds", got)
	}
}

func TestGloballyStalledChainNamesNobody(t *testing.T) {
	tr := newHeadTracker()
	// Nothing proposes: every head repeats. That is a stalled devnet, not a wedged client,
	// and naming all three here would be a false finding.
	for i := 0; i < wedgeTicks*3; i++ {
		tr.observe(map[string]uint64{"el-1": 7, "el-2": 7, "el-3": 7})
	}
	if got := tr.frozen(); len(got) != 0 {
		t.Fatalf("frozen() = %v, want none for a stalled chain", got)
	}
}

func TestResumingClientClearsItsStall(t *testing.T) {
	clients := []string{"el-1", "el-2"}
	tr := newHeadTracker()
	h := advance(tr, wedgeTicks-1, clients, map[string]bool{"el-2": true}, 10)
	// el-2 catches up before the threshold, so the counter has to reset rather than carry.
	h++
	tr.observe(map[string]uint64{"el-1": h, "el-2": h})
	h = advance(tr, wedgeTicks-1, clients, map[string]bool{"el-2": true}, h)
	if got := tr.frozen(); len(got) != 0 {
		t.Fatalf("frozen() = %v, want none after the client caught up", got)
	}
}

func TestAllButOneFrozenIsReportedInOrder(t *testing.T) {
	clients := []string{"el-1", "el-2", "el-3"}
	tr := newHeadTracker()
	advance(tr, wedgeTicks+1, clients, map[string]bool{"el-3": true, "el-1": true}, 200)
	got := tr.frozen()
	if want := []string{"el-1", "el-3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("frozen() = %v, want %v (sorted)", got, want)
	}
}

func TestParticipantIndexTiesTheTwoHalvesOfANode(t *testing.T) {
	for name, want := range map[string]string{
		"el-3-besu-lighthouse": "3",
		"cl-3-lighthouse-besu": "3",
		"el-12-geth-teku":      "12",
		"weird":                "",
	} {
		if got := participantIndex(name); got != want {
			t.Errorf("participantIndex(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestAFrozenClientWithNoPeersIsStarvedNotWedged(t *testing.T) {
	// A consensus client with no peers receives no blocks, so its execution client stands
	// still for a reason that is not the client's fault. Reporting that as a finding produced
	// one per scenario on a devnet whose peering had degraded.
	peers := map[string]int{"1": 0, "2": 3, "3": 2, "4": 2}
	wedged, starved := classifyFrozen([]string{"el-1-geth-lighthouse"}, peers)
	if len(wedged) != 0 {
		t.Fatalf("wedged = %v, want none: the client had no peers", wedged)
	}
	if len(starved) != 1 {
		t.Fatalf("starved = %v, want the one client", starved)
	}
}

func TestAFrozenClientWithPeersIsWedged(t *testing.T) {
	peers := map[string]int{"1": 3, "2": 3}
	wedged, starved := classifyFrozen([]string{"el-1-geth-lighthouse"}, peers)
	if len(wedged) != 1 || len(starved) != 0 {
		t.Fatalf("wedged=%v starved=%v, want the client reported as wedged", wedged, starved)
	}
}

func TestAnUnknownPeerCountErrsTowardReporting(t *testing.T) {
	wedged, starved := classifyFrozen([]string{"el-9-geth-lighthouse"}, map[string]int{"1": 3})
	if len(wedged) != 1 || len(starved) != 0 {
		t.Fatalf("wedged=%v starved=%v, want an unknown peer count reported rather than excused",
			wedged, starved)
	}
}

func TestRotationSkipsProtectedNodes(t *testing.T) {
	// Participant 1 is ethereum-package's sole consensus bootnode and has no boot nodes of
	// its own, so stranding it costs the whole devnet its discovery path.
	c := &chaos{els: make([]*el, 5), cfg: config{protected: map[int]bool{1: true}}}

	seen := map[int]int{}
	for i := 0; i < 12; i++ {
		n := c.nextMinority()
		if n == 1 {
			t.Fatalf("rotation returned the protected node on turn %d", i)
		}
		seen[n]++
	}
	if len(seen) != 4 {
		t.Fatalf("rotation covered %d nodes, want all 4 unprotected ones: %v", len(seen), seen)
	}
	for n, count := range seen {
		if count != 3 {
			t.Errorf("node %d chosen %d times, want an even 3 across 12 turns", n, count)
		}
	}
}

func TestEligibleIsEveryNodeWhenNothingIsProtected(t *testing.T) {
	c := &chaos{els: make([]*el, 4), cfg: config{protected: map[int]bool{}}}
	if got := c.eligible(); len(got) != 4 {
		t.Fatalf("eligible() = %v, want all four nodes", got)
	}
}

func TestAMajorityClientWithOnePeerRefusesTheScenario(t *testing.T) {
	// cl-1 peers only with the victim (node 3): cutting node 3 would island the anchor.
	peers := map[string]int{"1": 1, "2": 2, "3": 2, "4": 3}
	if !underPeered(peers, []int{1, 2, 4}) {
		t.Fatal("a majority client with one peer must refuse the scenario")
	}
	if underPeered(peers, []int{2, 4}) {
		t.Fatal("the under-peered node is not in this majority; nothing to refuse")
	}
	if underPeered(map[string]int{"2": 3}, []int{1, 2}) {
		t.Fatal("an unknown peer count is not a degraded mesh")
	}
}

// fakeEth answers the two calls checkGone makes of a client: eth_getCode and
// eth_getTransactionReceipt.
type fakeEth struct {
	code    map[common.Address][]byte
	receipt map[common.Hash]*types.Receipt
}

func (f *fakeEth) GetCode(addr common.Address, block string) hexutil.Bytes { return f.code[addr] }

// GetTransactionReceipt returns an interface so an unknown hash answers null.
func (f *fakeEth) GetTransactionReceipt(h common.Hash) any {
	if r, ok := f.receipt[h]; ok {
		return r
	}
	return nil
}

func fakeEL(t *testing.T, name string, f *fakeEth) *el {
	srv := rpc.NewServer()
	if err := srv.RegisterName("eth", f); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	return &el{name: name, c: ethclient.NewClient(rpc.DialInProc(srv))}
}

// A doomed transaction mined on the surviving branch at or below the anchor is the harness
// leaking, not the tree keeping a dead branch's write (pbt-devnet#19). Mined above the anchor,
// or not mined at all, the change surviving everywhere is still a finding; surviving on some
// clients only is a disagreement whatever the receipts say.
func TestCheckGoneCrossedPartition(t *testing.T) {
	doomed := common.HexToAddress("0x59e50111")
	tx := common.HexToHash("0xdfc3a277")
	mined := func(n int64) map[common.Hash]*types.Receipt {
		return map[common.Hash]*types.Receipt{tx: {
			Status: types.ReceiptStatusSuccessful, TxHash: tx, BlockNumber: big.NewInt(n), Logs: []*types.Log{},
		}}
	}
	for _, tc := range []struct {
		name    string
		codeOn  int // clients, of three, that still hold the doomed code at the anchor
		receipt map[common.Hash]*types.Receipt
		crossed bool
		want    string
	}{
		{"mined below the anchor", 3, mined(235), true, "crossed the partition and was mined on the surviving branch at block 235"},
		{"mined at the anchor", 3, mined(238), true, "at block 238"},
		{"re-mined above the anchor", 3, mined(240), false, "every client gives the same wrong answer"},
		{"never mined", 3, nil, false, "every client gives the same wrong answer"},
		{"present on one client only", 1, mined(235), false, "clients DISAGREE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var els []*el
			for i := range 3 {
				f := &fakeEth{receipt: tc.receipt}
				if i < tc.codeOn {
					f.code = map[common.Address][]byte{doomed: {0x60, 0x00}}
				}
				els = append(els, fakeEL(t, fmt.Sprintf("el-%d", i+1), f))
			}
			r := &run{
				minority: els[0], majority: els[1:], viaMin: &sender{sent: []common.Hash{tx}},
				doomed: []common.Address{doomed}, at: big.NewInt(238),
			}
			_, err := (&chaos{}).checkGone(context.Background(), scenarios["code-sole"], r)
			var crossed crossedError
			if err == nil || errors.As(err, &crossed) != tc.crossed || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v; want crossed=%v and %q", err, tc.crossed, tc.want)
			}
		})
	}
}

func TestPartitionSlotLeadsTheMinorityProposal(t *testing.T) {
	owner := func(v uint64) int { return int(v/10) + 1 } // validators 0-9 are node 1, 10-19 node 2, ...
	duties := []duty{{Slot: 100, ValidatorIndex: 5}, {Slot: 103, ValidatorIndex: 25}, {Slot: 104, ValidatorIndex: 12}, {Slot: 130, ValidatorIndex: 31}}
	for _, tc := range []struct {
		name string
		node int
		head uint64
		want uint64
		ok   bool
	}{
		{"cut minorityLead slots before the proposal", 2, 95, 100, true},
		{"a proposal exactly minorityLead ahead is cut now", 3, 99, 99, true},
		{"a proposal sooner than minorityLead is skipped", 1, 97, 0, false},
		{"a far proposal waits at most minorityWaitCap", 4, 100, 116, true},
		{"no proposal left in the duties", 2, 101, 0, false},
	} {
		got, ok := partitionSlot(duties, owner, tc.node, tc.head)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: got %d, %v; want %d, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}
