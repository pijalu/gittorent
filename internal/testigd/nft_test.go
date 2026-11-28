// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package testigd

import (
	"errors"
	"strings"
	"testing"
)

// TestNFTForwarderBuildsTheRuleArgs pins the exact argv handed to nft. The rule address
// is easy to get wrong in a way no compiler catches — the chain was once emitted twice,
// giving `ip nat nat pre`, which nft rejects and the gateway then silently downgrades to
// "mapping not installed".
func TestNFTForwarderBuildsTheRuleArgs(t *testing.T) {
	var got [][]string
	forwarder := &NFTForwarder{
		Table:       "nat",
		Chain:       "pre",
		InInterface: "wan0",
		Run: func(name string, args ...string) error {
			got = append(got, append([]string{name}, args...))
			return nil
		},
	}
	if err := forwarder.Add("TCP", 7000, 6881, "10.9.0.2"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	want := "nft add rule ip nat pre iifname wan0 tcp dport 7000 counter dnat to 10.9.0.2:6881"
	if len(got) != 1 || strings.Join(got[0], " ") != want {
		t.Fatalf("nft argv = %v, want %q", got, want)
	}

	// Asking twice must not add the rule twice: nft allows duplicates, and a chain
	// full of identical rules is invisible until the network misbehaves.
	if err := forwarder.Add("TCP", 7000, 6881, "10.9.0.2"); err != nil {
		t.Fatalf("second Add: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("a repeated mapping was forwarded twice: %v", got)
	}
}

// TestNFTForwarderDeletesByHandle covers the removal path: the rule is found in the
// chain listing and deleted by handle, because nft cannot name it otherwise.
func TestNFTForwarderDeletesByHandle(t *testing.T) {
	var ran [][]string
	forwarder := &NFTForwarder{
		Table: "nat",
		Chain: "pre",
		Run: func(name string, args ...string) error {
			ran = append(ran, append([]string{name}, args...))
			return nil
		},
		Output: func(name string, args ...string) (string, error) {
			return "table ip nat {\n\tchain pre {\n" +
				"\t\tiifname \"wan0\" tcp dport 7000 counter packets 3 bytes 180 dnat to 10.9.0.2:6881 # handle 7\n" +
				"\t}\n}\n", nil
		},
	}
	if err := forwarder.Add("tcp", 7000, 6881, "10.9.0.2"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := forwarder.Delete("tcp", 7000); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	last := strings.Join(ran[len(ran)-1], " ")
	if last != "nft delete rule ip nat pre handle 7" {
		t.Fatalf("delete argv = %q", last)
	}
	if err := forwarder.Delete("tcp", 7000); err == nil {
		t.Fatal("deleting a mapping twice reported success")
	}
}

// TestNFTForwarderRejectsImpossibleRules keeps a bad request from reaching nft, where
// the error would surface only in a log line.
func TestNFTForwarderRejectsImpossibleRules(t *testing.T) {
	forwarder := &NFTForwarder{Run: func(string, ...string) error {
		t.Fatal("nft was invoked for a rule that should have been rejected")
		return nil
	}}
	if err := forwarder.Add("tcp", 7000, 6881, "10.9.0.2"); err == nil {
		t.Fatal("a forwarder with no table or chain accepted a mapping")
	}
	withChain := &NFTForwarder{Table: "nat", Chain: "pre", Run: func(string, ...string) error { return nil }}
	if err := withChain.Add("sctp", 7000, 6881, "10.9.0.2"); err == nil {
		t.Fatal("an unsupported protocol was accepted")
	}
}

// TestNFTForwarderReportsNFTFailure checks the error path carries nft's own message:
// without it, a failed mapping looks like a working one in the gateway's log.
func TestNFTForwarderReportsNFTFailure(t *testing.T) {
	forwarder := &NFTForwarder{
		Table: "nat",
		Chain: "pre",
		Run: func(string, ...string) error {
			return errors.New("exit status 1: Error: No such file or directory")
		},
	}
	err := forwarder.Add("tcp", 7000, 6881, "10.9.0.2")
	if err == nil || !strings.Contains(err.Error(), "No such file or directory") {
		t.Fatalf("error = %v, want nft's own message", err)
	}
}
