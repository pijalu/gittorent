package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

type pointer struct {
	Torrent string `json:"torrent"`
	Peer    string `json:"peer"`
	Cache   string `json:"cache"`
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "make" {
		must(makeTorrent(os.Args[2], os.Args[3]))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "seed" {
		must(seed(os.Args[2], os.Args[3], os.Args[4]))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "tracker" {
		must(serveTracker(os.Args[2], os.Args[3]))
		return
	}
	must(remoteHelper())
}

func makeTorrent(root, output string) error {
	info := metainfo.Info{PieceLength: 256 * 1024}
	if err := info.BuildFromFilePath(root); err != nil {
		return err
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		return err
	}
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	if len(os.Args) > 4 {
		mi.Announce = os.Args[4]
	}
	f, err := os.Create(output)
	if err != nil {
		return err
	}
	if err := mi.Write(f); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Printf("snapshot=%s infohash=%s torrent=%s\n", info.Name, mi.HashInfoBytes().HexString(), output)
	return nil
}

func serveTracker(listen, seedAddress string) error {
	host, portText, err := net.SplitHostPort(seedAddress)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host).To4()
	if ip == nil {
		return fmt.Errorf("tracker test requires an IPv4 seed, got %q", host)
	}
	port, err := net.LookupPort("tcp", portText)
	if err != nil {
		return err
	}
	peers := []byte{ip[0], ip[1], ip[2], ip[3], byte(port >> 8), byte(port)}
	http.HandleFunc("/announce", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(bencode.MustMarshal(map[string]any{
			"interval": 900,
			"peers":    string(peers),
		}))
	})
	fmt.Printf("TRACKER addr=%s seed=%s\n", listen, seedAddress)
	return http.ListenAndServe(listen, nil)
}

func localConfig(dataDir string) *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dataDir
	cfg.ListenHost = torrent.LoopbackListenHost
	cfg.ListenPort = 0
	cfg.NoDHT = true
	cfg.DisableTrackers = true
	cfg.DisablePEX = true
	cfg.DisableUTP = true
	cfg.DisableIPv6 = true
	cfg.DisableWebtorrent = true
	cfg.DisableWebseeds = true
	cfg.NoDefaultPortForwarding = true
	return cfg
}

func seed(torrentPath, dataDir, listen string) error {
	cfg := localConfig(dataDir).SetListenAddr(listen)
	cfg.Seed = true
	client, err := torrent.NewClient(cfg)
	if err != nil {
		return err
	}
	defer client.Close()
	t, err := client.AddTorrentFromFile(torrentPath)
	if err != nil {
		return err
	}
	if err := t.VerifyData(); err != nil {
		return err
	}
	for _, addr := range client.ListenAddrs() {
		fmt.Printf("SEEDING infohash=%s addr=%s data=%s\n", t.InfoHash().HexString(), addr, dataDir)
	}
	select {}
}

func remoteHelper() error {
	if len(os.Args) < 3 {
		return fmt.Errorf("expected Git remote-helper arguments, got %q", os.Args)
	}
	pointerPath := strings.TrimPrefix(os.Args[2], "got::")
	in := bufio.NewReader(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimSpace(line)
		switch {
		case line == "capabilities":
			fmt.Fprint(out, "option\nconnect\n\n")
			if err := out.Flush(); err != nil {
				return err
			}
		case strings.HasPrefix(line, "option "):
			fmt.Fprintln(out, "ok")
			if err := out.Flush(); err != nil {
				return err
			}
		case line == "connect git-upload-pack":
			snapshot, err := fetchSnapshot(pointerPath)
			if err != nil {
				return err
			}
			fmt.Fprintln(out)
			if err := out.Flush(); err != nil {
				return err
			}
			cmd := exec.Command("git", "upload-pack", snapshot)
			cmd.Stdin = io.MultiReader(in, os.Stdin)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			return cmd.Run()
		case line == "":
			return nil
		default:
			return fmt.Errorf("unsupported helper command %q", line)
		}
	}
}

func fetchSnapshot(pointerPath string) (string, error) {
	data, err := os.ReadFile(pointerPath)
	if err != nil {
		return "", err
	}
	var p pointer
	if err := json.Unmarshal(data, &p); err != nil {
		return "", err
	}
	client, err := torrent.NewClient(localConfig(p.Cache))
	if err != nil {
		return "", err
	}
	defer client.Close()
	t, err := client.AddTorrentFromFile(p.Torrent)
	if err != nil {
		return "", err
	}
	addr, err := netResolveTCP(p.Peer)
	if err != nil {
		return "", err
	}
	t.AddPeers([]torrent.PeerInfo{{Addr: addr, Trusted: true}})
	select {
	case <-t.GotInfo():
	case <-time.After(30 * time.Second):
		return "", fmt.Errorf("timed out waiting for metainfo")
	}
	t.DownloadAll()
	select {
	case <-t.Complete().On():
	case <-time.After(60 * time.Second):
		return "", fmt.Errorf("timed out downloading %s", t.InfoHash().HexString())
	}
	info := t.Info()
	if info.Name != filepath.Base(info.Name) || info.Name == "." || info.Name == "" {
		return "", fmt.Errorf("unsafe torrent root %q", info.Name)
	}
	return filepath.Join(p.Cache, info.Name), nil
}

func netResolveTCP(address string) (torrent.PeerRemoteAddr, error) {
	return torrent.StringAddr(address), nil
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "got-poc:", err)
		os.Exit(1)
	}
}
