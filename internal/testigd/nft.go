// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package testigd

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// NFTForwarder turns a requested port mapping into a real nftables DNAT rule, which is
// what a router does when it honours UPnP. It is the difference between a gateway that
// answers politely and one that actually makes the mapped port reachable.
//
// It shells out to `nft`, so it needs the privileges nft needs: the end-to-end script
// runs it inside the router network namespace as root.
type NFTForwarder struct {
	// Table and Chain name an existing nat prerouting chain, e.g. Table "ip" and
	// Chain "pre" for the chain nft shows as `table ip nat { chain pre { … } }`.
	Table string
	Chain string
	// InInterface restricts the rule to packets arriving from the outside, e.g. "wan0".
	InInterface string
	// Run executes a command; nil means exec.Command. Tests substitute a recorder.
	Run func(name string, args ...string) error
	// Output captures a command's stdout; nil means exec.Command. Tests substitute it.
	Output func(name string, args ...string) (string, error)

	mut   sync.Mutex
	rules map[string]bool
}

// Add installs a DNAT rule forwarding protocol/externalPort to internalClient:internalPort.
func (f *NFTForwarder) Add(protocol string, externalPort, internalPort int, internalClient string) error {
	if err := f.validate(protocol); err != nil {
		return err
	}
	key := ruleKey(protocol, externalPort)
	f.mut.Lock()
	defer f.mut.Unlock()
	if f.rules == nil {
		f.rules = make(map[string]bool)
	}
	if f.rules[key] {
		return nil
	}
	args := append(f.chainArgs("add", "rule"), f.matchArgs(protocol, externalPort)...)
	args = append(args, "counter", "dnat", "to", internalClient+":"+strconv.Itoa(internalPort))
	if err := f.run("nft", args...); err != nil {
		return fmt.Errorf("nft add rule: %w", err)
	}
	f.rules[key] = true
	return nil
}

// Delete removes the rule installed for protocol/externalPort.
func (f *NFTForwarder) Delete(protocol string, externalPort int) error {
	if err := f.validate(protocol); err != nil {
		return err
	}
	key := ruleKey(protocol, externalPort)
	f.mut.Lock()
	defer f.mut.Unlock()
	if !f.rules[key] {
		return errors.New("no such mapping")
	}
	handle, err := f.handle(protocol, externalPort)
	if err != nil {
		return err
	}
	args := append(f.chainArgs("delete", "rule"), "handle", handle)
	if err := f.run("nft", args...); err != nil {
		return fmt.Errorf("nft delete rule: %w", err)
	}
	delete(f.rules, key)
	return nil
}

func (f *NFTForwarder) validate(protocol string) error {
	if f.Table == "" || f.Chain == "" {
		return errors.New("nft forwarder: table and chain are required")
	}
	switch strings.ToLower(protocol) {
	case "tcp", "udp":
		return nil
	}
	return fmt.Errorf("nft forwarder: unsupported protocol %q", protocol)
}

// chainArgs returns the address of the chain, so every command names the same one.
func (f *NFTForwarder) chainArgs(verb, object string) []string {
	args := []string{verb, object, "ip", f.Table}
	return append(args, strings.Fields(f.Chain)...)
}

// matchArgs is the selector of the rule: arrivals from outside, on one port.
func (f *NFTForwarder) matchArgs(protocol string, externalPort int) []string {
	var args []string
	if f.InInterface != "" {
		args = append(args, "iifname", f.InInterface)
	}
	return append(args, strings.ToLower(protocol), "dport", strconv.Itoa(externalPort))
}

// handle finds the nftables handle of the rule that maps this port, which is how a rule
// is deleted from a chain that has other rules in it.
func (f *NFTForwarder) handle(protocol string, externalPort int) (string, error) {
	out, err := f.output(append([]string{"-a"}, f.chainArgs("list", "chain")...)...)
	if err != nil {
		return "", fmt.Errorf("nft list chain: %w", err)
	}
	selector := regexp.MustCompile(`(?m)^.*\b` + regexp.QuoteMeta(strings.ToLower(protocol)) +
		` dport ` + strconv.Itoa(externalPort) + `\b.*# handle (\d+)`)
	match := selector.FindStringSubmatch(out)
	if match == nil {
		return "", fmt.Errorf("no nftables rule for %s/%d", protocol, externalPort)
	}
	return match[1], nil
}

func (f *NFTForwarder) run(name string, args ...string) error {
	if f.Run != nil {
		return f.Run(name, args...)
	}
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		// stderr is the only place nft says which token it rejected, and a gateway
		// that fails silently leaves a publisher believing it is reachable.
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (f *NFTForwarder) output(args ...string) (string, error) {
	if f.Output != nil {
		return f.Output("nft", args...)
	}
	out, err := exec.Command("nft", args...).Output()
	return string(out), err
}

func ruleKey(protocol string, externalPort int) string {
	return strings.ToLower(protocol) + "/" + strconv.Itoa(externalPort)
}
