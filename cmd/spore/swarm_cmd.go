package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"

	"spore/internal/manifest"
	"spore/internal/swarm"
)

func cmdSwarm(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: spore swarm <init | join | list | show> [flags]")
	}
	swarmsDir, err := swarm.SwarmsDir()
	if err != nil {
		return err
	}

	switch args[0] {
	case "init":
		fs := pflag.NewFlagSet("swarm init", pflag.ExitOnError)
		name := fs.String("name", "", "team swarm name (e.g. acme-ai)")
		org := fs.String("org", "", "publisher org handle (defaults to --name)")
		indexURL := fs.String("index", "", "optional private manifest index URL or path")
		tracker := fs.String("tracker", "", "optional private BitTorrent tracker URL")
		relay := fs.String("relay", "", "optional private remote relay URL (e.g. https://relay.acme.internal)")
		lanOnly := fs.Bool("lan-only", true, "default to LAN-only / no public DHT for this swarm")
		fs.Parse(args[1:])

		if *name == "" && len(fs.Args()) > 0 {
			*name = fs.Args()[0]
		}
		if err := swarm.ValidateSwarmName(*name); err != nil {
			return fmt.Errorf("usage: spore swarm init --name <team> [flags] (%w)", err)
		}
		if *org == "" {
			*org = *name
		}
		if err := os.MkdirAll(swarmsDir, 0o700); err != nil {
			return err
		}
		keyPath := filepath.Join(swarmsDir, *name+".pem")
		var pub string
		if _, err := os.Stat(keyPath); err == nil {
			return fmt.Errorf("swarm key %s already exists; choose another --name", keyPath)
		}
		pub, err = manifest.GenerateKeypair(keyPath)
		if err != nil {
			return err
		}
		_, pqPub, _ := manifest.PubKeysFromPEM(keyPath)
		psk, err := swarm.GeneratePSK()
		if err != nil {
			return err
		}

		ps := &swarm.PrivateSwarm{
			Name:           *name,
			Org:            *org,
			PubKeyEd25519:  pub,
			PubKeyMLDSA65:  pqPub,
			PSK:            psk,
			IndexURL:       *indexURL,
			TrackerURL:     *tracker,
			RelayURL:       *relay,
			LANOnly:        *lanOnly,
			PrivateKeyPath: keyPath,
		}
		if err := swarm.SavePrivateSwarm(swarmsDir, ps); err != nil {
			return err
		}
		if kr, err := manifest.DefaultKeyring(); err == nil {
			_ = kr.Pin(*org, pub)
			if pqPub != "" {
				_ = kr.PinPQ(*org, pqPub)
			}
		}

		invite, err := ps.EncodeInvite()
		if err != nil {
			return err
		}
		fmt.Printf("Created post-quantum private team swarm %q!\n", ps.Name)
		fmt.Printf("  Org Ed25519  : %s\n", ps.PubKeyEd25519)
		if ps.PubKeyMLDSA65 != "" {
			fmt.Printf("  Org ML-DSA-65: %.28s... (NIST FIPS 204)\n", ps.PubKeyMLDSA65)
		}
		fmt.Printf("  Signing Key  : %s (keep private — publisher only)\n", keyPath)
		fmt.Printf("  LAN-Only     : %v\n\n", ps.LANOnly)
		fmt.Println("Share this invite token with teammates:")
		fmt.Printf("  spore swarm join %s\n", invite)
		return nil

	case "join":
		if len(args) < 2 {
			return fmt.Errorf("usage: spore swarm join <spore-invite://...>")
		}
		ps, err := swarm.DecodeInvite(args[1])
		if err != nil {
			return err
		}
		if err := swarm.SavePrivateSwarm(swarmsDir, ps); err != nil {
			return err
		}
		kr, err := manifest.DefaultKeyring()
		if err != nil {
			return err
		}
		if err := kr.Pin(ps.Org, ps.PubKeyEd25519); err != nil {
			return err
		}
		if ps.PubKeyMLDSA65 != "" {
			if err := kr.PinPQ(ps.Org, ps.PubKeyMLDSA65); err != nil {
				return err
			}
			fmt.Printf("Joined post-quantum private swarm %q (pinned Ed25519 + ML-DSA-65 keys for org %q).\n", ps.Name, ps.Org)
		} else {
			fmt.Printf("Joined private swarm %q (pinned org %q key %s).\n", ps.Name, ps.Org, ps.PubKeyEd25519)
		}
		fmt.Printf("Use with: spore run --swarm %s <target>  or  spore share --swarm %s <model>\n", ps.Name, ps.Name)
		return nil

	case "list", "ls":
		list, err := swarm.ListPrivateSwarms(swarmsDir)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Println("No private team swarms configured. Create one with: spore swarm init --name myteam")
			return nil
		}
		fmt.Printf("%-18s %-14s %-9s %-10s %s\n", "SWARM", "ORG", "ROLE", "LAN-ONLY", "PUBKEY")
		fmt.Println(strings.Repeat("─", 82))
		for _, s := range list {
			role := "member"
			if s.PrivateKeyPath != "" {
				role = "publisher"
			}
			fmt.Printf("%-18s %-14s %-9s %-10v %.20s...\n", s.Name, s.Org, role, s.LANOnly, s.PubKeyEd25519)
		}
		return nil

	case "show":
		if len(args) < 2 {
			return fmt.Errorf("usage: spore swarm show <name>")
		}
		ps, err := swarm.LoadPrivateSwarm(swarmsDir, args[1])
		if err != nil {
			return err
		}
		invite, _ := ps.EncodeInvite()
		fmt.Printf("Swarm       : %s\n", ps.Name)
		fmt.Printf("Org         : %s\n", ps.Org)
		fmt.Printf("PubKey      : %s\n", ps.PubKeyEd25519)
		fmt.Printf("LAN-Only    : %v\n", ps.LANOnly)
		if ps.IndexURL != "" {
			fmt.Printf("Index URL   : %s\n", ps.IndexURL)
		}
		if ps.TrackerURL != "" {
			fmt.Printf("Tracker URL : %s\n", ps.TrackerURL)
		}
		if ps.RelayURL != "" {
			fmt.Printf("Relay URL   : %s\n", ps.RelayURL)
		}
		fmt.Printf("Invite      : %s\n", invite)
		return nil

	default:
		return fmt.Errorf("unknown swarm action %q (use init, join, list, or show)", args[0])
	}
}

func loadSwarmProfile(name string) (*swarm.PrivateSwarm, error) {
	if strings.TrimSpace(name) == "" {
		return nil, nil
	}
	dir, err := swarm.SwarmsDir()
	if err != nil {
		return nil, err
	}
	return swarm.LoadPrivateSwarm(dir, name)
}
