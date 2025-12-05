package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
	"tailscale.com/client/tailscale/v2"
)

var (
	tailnet string
	apiKey  string
)

var rootCmd = &cobra.Command{
	Use:   "tailscale-key-expiry",
	Short: "Check Tailscale device key expiry status",
	Long:  `A CLI tool to monitor Tailscale device key expiration and alert on expired or soon-to-expire keys.`,
	RunE:  run,
}

func init() {
	rootCmd.Flags().StringVarP(&tailnet, "tailnet", "t", os.Getenv("TAILNET"), "Tailscale tailnet")
	rootCmd.Flags().StringVarP(&apiKey, "api-key", "k", os.Getenv("API_KEY"), "Tailscale API key")
}

func run(cmd *cobra.Command, args []string) error {
	if apiKey == "" {
		return fmt.Errorf("api-key is required (set via --api-key flag or API_KEY env var)")
	}

	client := &tailscale.Client{
		Tailnet: tailnet,
		APIKey:  apiKey,
	}

	devices, err := client.Devices().List(context.Background())
	if err != nil {
		return fmt.Errorf("failed to list devices: %w", err)
	}

	for _, device := range devices {
		if !device.Expires.IsZero() {
			fmt.Printf("%s: %s, KeyExpiryDisabled: %v\n", device.Name, device.Expires.String(), device.KeyExpiryDisabled)
			if device.KeyExpiryDisabled && device.Expires.Before(time.Now()) {
				fmt.Printf("ALERT: %s key has expired but expiry is disabled!\n", device.Name)
				continue
			}
			if !device.KeyExpiryDisabled && device.Expires.Before(time.Now()) {
				fmt.Printf("ALERT: %s key has expired!\n", device.Name)
				continue
			}
			if device.Expires.Before(time.Now().AddDate(0, 0, 7)) && !device.KeyExpiryDisabled {
				fmt.Printf("WARNING: %s key expiry is within 7 days!\n", device.Name)
				continue
			}
		} else {
			fmt.Printf("%s: no key expiry\n", device.Name)
		}
	}

	return nil
}

func main() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
