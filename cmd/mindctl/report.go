package main

import (
	"encoding/json"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/storage"
)

// report is what another service may show about this router. Its inner fields
// keep the management API's PascalCase names. It never holds content, endpoint
// URLs or credentials.
type report struct {
	Version     int                         `json:"version"`
	Mindctl     string                      `json:"mindctl"`
	ComputerID  string                      `json:"computerId,omitempty"`
	GeneratedAt time.Time                   `json:"generatedAt"`
	Limits      []storage.SubscriptionLimit `json:"limits"`
	Usage       map[string]reportUsage      `json:"usage"`
	Recent      []storage.UsageAttempt      `json:"recent"`
	Models      []reportModel               `json:"models"`
	Settings    config.SettingsStatus       `json:"settings"`
}

type reportUsage struct {
	BucketSeconds int64              `json:"bucketSeconds"`
	Rows          []storage.UsageRow `json:"rows"`
}

type reportModel struct{ ID, Provider, Tier string }

func newReportCommand(settings *viper.Viper) *cobra.Command {
	return &cobra.Command{
		Use:   "report",
		Short: "Print this router's usage and subscription limits as JSON",
		Long: "Print this router's usage, subscription limits, recent attempts and models as JSON, for\n" +
			"another service to show. It holds no prompts, answers, endpoint URLs or credentials.\n" +
			"Limits are the latest that Claude and ChatGPT sent with a response, and the latest that\n" +
			"the router read of a Cursor plan. It also says which synced settings are in force, see\n" +
			"mindctl config sync.",
		Args: noArgs("unexpected arguments for report"),
		RunE: func(command *cobra.Command, _ []string) error {
			path, err := selectedConfigPath(command, settings)
			if err != nil {
				return err
			}
			cfg, synced, err := config.ReadSynced(path)
			if err != nil {
				return err
			}
			db, err := openHistoryStorage(command.Context(), cfg, os.LookupEnv)
			if err != nil {
				return err
			}
			defer db.Close()

			now := time.Now().UTC()
			built := report{Version: 1, Mindctl: version, ComputerID: cfg.ComputerID, GeneratedAt: now, Usage: map[string]reportUsage{}, Models: []reportModel{},
				Settings: synced.Status(cfg)}
			for name, filter := range map[string]storage.UsageFilter{
				"24h": {Since: now.Add(-24 * time.Hour), Bucket: time.Hour, Recent: 50},
				"30d": {Since: now.Add(-30 * 24 * time.Hour), Bucket: 24 * time.Hour},
			} {
				usage, err := db.UsageReport(command.Context(), filter)
				if err != nil {
					return err
				}
				built.Usage[name] = reportUsage{BucketSeconds: int64(filter.Bucket.Seconds()), Rows: usage.Rows}
				if filter.Recent > 0 {
					built.Recent = usage.Recent
				}
			}
			// The longest allowance is a week: an account unused for longer has a full one.
			if built.Limits, err = db.Limits(command.Context(), now.Add(-7*24*time.Hour)); err != nil {
				return err
			}
			for _, model := range cfg.Models {
				if model.Available {
					built.Models = append(built.Models, reportModel{ID: model.ID, Provider: model.Provider, Tier: model.Tier})
				}
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(built)
		},
	}
}
