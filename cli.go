package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/spf13/cobra"

	"github.com/3dev/dnsServer/config"
	"github.com/3dev/dnsServer/model"
)

// Version is set at build time via -ldflags "-X main.Version=...".
var Version = "dev"

// ServerRunner starts the DNS and embedded web UI servers with the resolved config.
type ServerRunner func(ctx context.Context, cfg *config.Config) error

// NewRootCmd builds the Cobra root command and all subcommands.
func NewRootCmd(runner ServerRunner) *cobra.Command {
	var configPath string

	rootCmd := &cobra.Command{
		Use:   "dnsServer",
		Short: "Local DNS server with an embedded web UI for testing and simulating domains",
		Long: "dnsServer is a lightweight local DNS server (UDP + TCP) with an embedded web UI " +
			"for testing, development, and simulating domains, subdomains, and DNS records " +
			"(A, AAAA, CNAME, TXT, MX, NS, SRV, PTR) without editing /etc/hosts or external DNS.",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.LoadWithFlags(configPath, cmd.Flags())
			if err != nil {
				return err
			}
			return runner(cmd.Context(), cfg)
		},
	}

	pf := rootCmd.PersistentFlags()
	pf.StringVarP(&configPath, "config", "c", "", "path to YAML config file (defaults to ./config/config.yaml)")
	pf.String("dns-addr", ":5353", "listen address for the DNS server (UDP and TCP)")
	pf.String("http-addr", ":8080", "listen address for the embedded web UI and REST API")
	pf.StringP("data-file", "d", "./data/records.json", "path to the JSON persistence file")
	pf.Bool("upstream-enabled", true, "forward unknown domains to upstream DNS (false = NXDOMAIN)")
	pf.String("upstream-addr", "1.1.1.1:53", "upstream DNS resolver address (host:port)")
	pf.Uint32("default-ttl", 300, "default TTL in seconds when omitted on a record")
	pf.String("log-level", "info", "log level: debug, info, warn, or error")
	pf.String("log-format", "text", "log format: text or json")

	serveCmd := &cobra.Command{
		Use:          "serve",
		Short:        "Start the DNS server and embedded web UI",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.LoadWithFlags(configPath, cmd.Flags())
			if err != nil {
				return err
			}
			return runner(cmd.Context(), cfg)
		},
	}

	configCmd := &cobra.Command{
		Use:          "config",
		Short:        "Print the effective resolved configuration as JSON",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.LoadWithFlags(configPath, cmd.Flags())
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(cfg)
		},
	}

	var (
		lookupServer string
		lookupTCP    bool
	)
	lookupCmd := &cobra.Command{
		Use:          "lookup <domain> [type]",
		Short:        "Query a running DNS server for a domain and record type",
		Args:         cobra.RangeArgs(1, 2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadWithFlags(configPath, cmd.Flags())
			if err != nil {
				return err
			}

			name := model.NormalizeDomainName(args[0])
			if err := model.ValidateDomainName(name, false); err != nil {
				return err
			}

			rt := "A"
			if len(args) == 2 {
				rt = strings.ToUpper(strings.TrimSpace(args[1]))
			}
			qtype, ok := dns.StringToType[rt]
			if !ok {
				return fmt.Errorf("%w: unsupported record type %q", model.ErrValidation, rt)
			}

			target := strings.TrimSpace(lookupServer)
			if target == "" {
				target = defaultLookupTarget(cfg.DNSAddr)
			}

			network := "udp"
			if lookupTCP {
				network = "tcp"
			}

			req := new(dns.Msg)
			req.SetQuestion(dns.Fqdn(name), qtype)
			req.RecursionDesired = true

			client := &dns.Client{Net: network, Timeout: 5 * time.Second}
			resp, _, err := client.ExchangeContext(cmd.Context(), req, target)
			if err != nil {
				return fmt.Errorf("dns lookup %s %s via %s (%s): %w", name, rt, target, network, err)
			}

			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "Server: %s (%s)\n", target, network)
			_, _ = fmt.Fprintf(out, "Query:  %s %s\n", name, rt)
			_, _ = fmt.Fprintf(out, "Status: %s (authoritative=%t)\n", dns.RcodeToString[resp.Rcode], resp.Authoritative)
			if len(resp.Answer) == 0 {
				_, _ = fmt.Fprintln(out, "Answers: (none)")
				return nil
			}
			_, _ = fmt.Fprintln(out, "Answers:")
			for _, rr := range resp.Answer {
				_, _ = fmt.Fprintf(out, "  %s\n", rr.String())
			}
			return nil
		},
	}
	lookupCmd.Flags().StringVarP(&lookupServer, "server", "s", "", "DNS server address host:port (defaults to local --dns-addr)")
	lookupCmd.Flags().BoolVar(&lookupTCP, "tcp", false, "send the query over TCP instead of UDP")

	versionCmd := &cobra.Command{
		Use:   "version",
		Short: "Print the dnsServer version",
		Run: func(cmd *cobra.Command, _ []string) {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "dnsServer %s\n", Version)
		},
	}

	rootCmd.AddCommand(serveCmd, configCmd, lookupCmd, versionCmd)
	return rootCmd
}

func defaultLookupTarget(dnsAddr string) string {
	host, port, err := net.SplitHostPort(dnsAddr)
	if err != nil {
		return "127.0.0.1:5353"
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, port)
}
