package main

import (
	"strings"
	"testing"

	"github.com/CPerezz/pbt-devnet/internal/migmon"
)

func TestSelfConvertFlags(t *testing.T) {
	prod := &migmon.ProducerRecord{Anchor: 812, AnchorHash: "0xanchor"}
	for _, tc := range []struct {
		client, datadir string
		want            []string
	}{
		{"geth", "/data/geth/execution-data", []string{
			"--pbt.import.preimages=/data/geth/execution-data/pbt-swap/preimages.bin",
			"--pbt.import.anchor=0xanchor",
			"--pbt.import.force",
			"--history.state=8",
		}},
		{"nethermind", "/data/nethermind/execution-data", []string{
			"--Pbt.MigrationPreimagesPath=/data/nethermind/execution-data/pbt-swap/preimages.bin",
			"--Pbt.MigrationAnchor=812",
		}},
		{"besu", "/data/besu/execution-data", []string{
			"--Xpbt-migration-self-convert=true",
			"--Xpbt-preimages-file=/data/besu/execution-data/pbt-swap/preimages.bin",
			"--Xpbt-snapshot-anchor-block-hash=0xanchor",
		}},
	} {
		t.Run(tc.client, func(t *testing.T) {
			flags := selfConvertFlags(tc.client, tc.datadir, prod)
			// A snapshot flag would make the client import the producer's tree instead
			// of converting its own state.
			for _, snapshot := range []string{"--pbt.import.snapshot", "MigrationSnapshotPath", "--Xpbt-snapshot-file"} {
				if strings.Contains(flags, snapshot) {
					t.Fatalf("flags %q name a snapshot (%s)", flags, snapshot)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(flags, want+"\n") {
					t.Fatalf("flags %q missing the line %q", flags, want)
				}
			}
		})
	}
	if flags := selfConvertFlags("erigon", "/data/erigon/execution-data", prod); flags != "" {
		t.Fatalf("erigon has no self-conversion swap, got flags %q", flags)
	}
}
