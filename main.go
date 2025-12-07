package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"
	"tailscale.com/client/tailscale/v2"
)

var (
	tailnet      string
	apiKey       string
	mode         string
	slackWebhook string
	warningDays  int
)

type DeviceStatus struct {
	Name              string         `json:"name"`
	Expires           tailscale.Time `json:"expires,omitempty"`
	KeyExpiryDisabled bool           `json:"key_expiry_disabled"`
	Status            string         `json:"status"`
}

type SlackMessage struct {
	Text        string            `json:"text,omitempty"`
	Attachments []SlackAttachment `json:"attachments,omitempty"`
}

type SlackAttachment struct {
	Color  string       `json:"color,omitempty"`
	Text   string       `json:"text"`
	Fields []SlackField `json:"fields,omitempty"`
}

type SlackField struct {
	Title string `json:"title"`
	Value string `json:"value"`
	Short bool   `json:"short"`
}

var rootCmd = &cobra.Command{
	Use:   "tailscale-key-expiry",
	Short: "Check Tailscale device key expiry status",
	Long:  `A CLI tool to monitor Tailscale device key expiration and alert on expired or soon-to-expire keys.`,
	RunE:  run,
}

func init() {
	rootCmd.Flags().StringVarP(&tailnet, "tailnet", "t", os.Getenv("TAILNET"), "Tailscale tailnet")
	rootCmd.Flags().StringVarP(&apiKey, "api-key", "k", os.Getenv("API_KEY"), "Tailscale API key")
	rootCmd.Flags().StringVarP(&mode, "mode", "m", "text", "Output mode: text, json, or slack")
	rootCmd.Flags().StringVarP(&slackWebhook, "slack-webhook", "s", os.Getenv("SLACK_WEBHOOK"), "Slack webhook URL (required for slack mode)")
	rootCmd.Flags().IntVarP(&warningDays, "warning-days", "w", 7, "Number of days before expiry to warn")
}

func run(cmd *cobra.Command, args []string) error {
	if apiKey == "" {
		return fmt.Errorf("api-key is required (set via --api-key flag or API_KEY env var)")
	}

	if mode == "slack" && slackWebhook == "" {
		return fmt.Errorf("slack-webhook is required when using slack mode (set via --slack-webhook flag or SLACK_WEBHOOK env var)")
	}

	client := &tailscale.Client{
		Tailnet: tailnet,
		APIKey:  apiKey,
	}

	devices, err := client.Devices().List(context.Background())
	if err != nil {
		return fmt.Errorf("failed to list devices: %w", err)
	}

	var statuses []DeviceStatus
	now := time.Now()
	warningThreshold := now.AddDate(0, 0, warningDays)

	for _, device := range devices {
		status := DeviceStatus{
			Name:              device.Name,
			Expires:           device.Expires,
			KeyExpiryDisabled: device.KeyExpiryDisabled,
			Status:            "ok",
		}

		if !device.Expires.IsZero() {
			if device.KeyExpiryDisabled && device.Expires.Before(now) {
				status.Status = "expired_disabled"
			} else if !device.KeyExpiryDisabled && device.Expires.Before(now) {
				status.Status = "expired"
			} else if device.Expires.Before(warningThreshold) && !device.KeyExpiryDisabled {
				status.Status = "expiring_soon"
			}
		} else {
			status.Status = "no_expiry"
		}

		statuses = append(statuses, status)
	}

	switch mode {
	case "json":
		return outputJSON(statuses)
	case "slack":
		return sendSlackNotification(statuses)
	default:
		return outputText(statuses)
	}
}

func outputJSON(statuses []DeviceStatus) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(statuses)
}

func outputText(statuses []DeviceStatus) error {
	for _, status := range statuses {
		if status.Expires.IsZero() {
			fmt.Printf("%s: no key expiry\n", status.Name)
			continue
		}

		fmt.Printf("%s: %s, KeyExpiryDisabled: %v\n", status.Name, status.Expires.String(), status.KeyExpiryDisabled)

		switch status.Status {
		case "expired_disabled":
			fmt.Printf("ALERT: %s key has expired but expiry is disabled!\n", status.Name)
		case "expired":
			fmt.Printf("ALERT: %s key has expired!\n", status.Name)
		case "expiring_soon":
			fmt.Printf("WARNING: %s key expiry is within %d days!\n", status.Name, warningDays)
		}
	}
	return nil
}

func sendSlackNotification(statuses []DeviceStatus) error {
	var alerts []DeviceStatus
	for _, status := range statuses {
		if status.Status == "expired" || status.Status == "expired_disabled" || status.Status == "expiring_soon" {
			alerts = append(alerts, status)
		}
	}

	if len(alerts) == 0 {
		fmt.Println("No devices with expired or expiring keys found")
		return nil
	}

	message := SlackMessage{
		Text: fmt.Sprintf("🔑 Tailscale Key Expiry Alert: %d device(s) require attention", len(alerts)),
	}

	for _, alert := range alerts {
		var color, statusText string
		switch alert.Status {
		case "expired":
			color = "danger"
			statusText = "🚨 EXPIRED"
		case "expired_disabled":
			color = "warning"
			statusText = "⚠️  EXPIRED (but expiry disabled)"
		case "expiring_soon":
			color = "warning"
			statusText = fmt.Sprintf("⏰ Expiring within %d days", warningDays)
		}

		attachment := SlackAttachment{
			Color: color,
			Fields: []SlackField{
				{
					Title: "Device",
					Value: alert.Name,
					Short: true,
				},
				{
					Title: "Status",
					Value: statusText,
					Short: true,
				},
			},
		}

		if !alert.Expires.IsZero() {
			attachment.Fields = append(attachment.Fields, SlackField{
				Title: "Expiry Date",
				Value: alert.Expires.Format("2006-01-02 15:04:05 MST"),
				Short: true,
			})
		}

		message.Attachments = append(message.Attachments, attachment)
	}

	payload, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("failed to marshal Slack message: %w", err)
	}

	resp, err := http.Post(slackWebhook, "application/json", bytes.NewBuffer(payload))
	if err != nil {
		return fmt.Errorf("failed to send Slack notification: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Slack webhook returned status %d", resp.StatusCode)
	}

	fmt.Printf("Slack notification sent successfully for %d device(s)\n", len(alerts))
	return nil
}

func main() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
