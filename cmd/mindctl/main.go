// Command mindctl sets up coding harnesses to use the Mindctl gateway and runs
// the gateway core and its operational endpoints.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/jedib0t/go-pretty/v6/text"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/storm-software/mindctl/internal/app"
	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/storage"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
	"gopkg.in/yaml.v3"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mindctl:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	command := newRootCommand(ctx, stdout, stderr)
	command.SetArgs(normalizeLegacyConfigFlag(args))

	return command.ExecuteContext(ctx)
}

func normalizeLegacyConfigFlag(args []string) []string {
	normalized := make([]string, len(args))
	for index, arg := range args {
		switch {
		case arg == "-config":
			normalized[index] = "--config"
		case strings.HasPrefix(arg, "-config="):
			normalized[index] = "--" + arg[1:]
		default:
			normalized[index] = arg
		}
	}

	return normalized
}

func newRootCommand(ctx context.Context, stdout, stderr io.Writer) *cobra.Command {
	settings := viper.New()
	var debug bool
	root := &cobra.Command{
		Use:   "mindctl",
		Short: "Route coding harnesses through the Mindctl gateway",
		Long: "Point Claude Code, Codex, or Cursor at the Mindctl gateway. Without a harness\n" +
			"flag, mindctl lists the harnesses and asks which ones to use.\n\n" +
			"--off parks the router settings so the harness uses its provider directly,\n" +
			"--on restores them, and --uninstall removes them.\n\n" +
			"Run the gateway itself with `mindctl serve`.",
		Example: "  mindctl\n  mindctl --claude\n  mindctl --codex --claude\n  mindctl --cursor\n" +
			"  mindctl --off --codex\n  mindctl --on --codex\n  mindctl --uninstall --claude",
		Args:          noArgs("unexpected positional arguments"),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(command *cobra.Command, _ []string) error {
			action := setupAction
			for _, mode := range []struct {
				flag   string
				action harnessAction
			}{{"off", offAction}, {"on", onAction}, {"uninstall", uninstallAction}} {
				if enabled, _ := command.Flags().GetBool(mode.flag); enabled {
					action = mode.action
				}
			}

			return runHarnessAction(command, requestedHarnesses(command), action)
		},
	}

	addHarnessFlags(root, "set up")
	root.Flags().Bool("off", false, "turn the router off for the selected harnesses, keeping its settings")
	root.Flags().Bool("on", false, "turn the router back on for the selected harnesses")
	root.Flags().Bool("uninstall", false, "remove the router settings from the selected harnesses")
	root.MarkFlagsMutuallyExclusive("off", "on", "uninstall")
	root.AddCommand(
		newHarnessActionCommand("off", "Route harnesses to their providers directly, keeping router settings", offAction),
		newHarnessActionCommand("on", "Route harnesses through the Mindctl router again", onAction),
		newHarnessActionCommand("uninstall", "Remove the router settings from harnesses", uninstallAction),
	)

	var homeJWT string
	var homeDisableCluster bool
	serve := &cobra.Command{
		Use:   "serve",
		Short: "Run the Mindctl gateway",
		Args:  noArgs("unexpected arguments for serve"),
		RunE: func(command *cobra.Command, _ []string) error {
			path, err := selectedConfigPath(command, settings)
			if err != nil {
				return err
			}

			settings.SetConfigFile(path)
			if err := settings.ReadInConfig(); err != nil {
				return fmt.Errorf("read config: %w", err)
			}

			return runGateway(
				ctx,
				settings.ConfigFileUsed(),
				stderr,
				command.Flags().Changed("debug"),
				debug,
				homeJWT,
				homeDisableCluster,
			)
		},
	}
	serve.Flags().StringVar(&homeJWT, "home-jwt", "", "delegate named-model accounts to Home using this bootstrap JWT")
	serve.Flags().BoolVar(&homeDisableCluster, "home-disable-cluster-discovery", false, "skip Home cluster discovery")
	serve.AddCommand(newServiceCommand())
	root.AddCommand(serve)

	root.SetOut(stdout)
	root.SetErr(stderr)
	root.PersistentFlags().String("config", "config.example.yaml", "gateway YAML configuration")
	root.PersistentFlags().BoolVar(&debug, "debug", false, "write detailed router traces to the user cache directory")
	if err := settings.BindPFlag("config", root.PersistentFlags().Lookup("config")); err != nil {
		panic(fmt.Sprintf("bind config flag: %v", err))
	}

	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print build version information",
		Args:  noArgs("unexpected arguments for version"),
		RunE: func(command *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(command.OutOrStdout(), "version=%s\ncommit=%s\ndate=%s\n", version, commit, date)
			return err
		},
	})

	root.AddCommand(newConfigCommand(settings), newContextCommand(ctx))
	root.AddCommand(
		newStatusCommand(settings),
		newModelCommand(settings),
		newProviderCommand(settings),
		newHistoryCommand(settings),
		newSavingsCommand(settings),
		newReportCommand(settings),
		newXrayCommand(settings),
		newLoginCommand(),
		newCredentialsCommand(),
		newVertexCommand(),
		newDiscoverCommand(),
		newDashboardCommand(ctx, stderr),
		newRelayCommand(ctx),
		newRemoteCommand(ctx, settings),
		newThreadCommand(ctx, settings),
	)

	return root
}

func newStatusCommand(settings *viper.Viper) *cobra.Command {
	return &cobra.Command{
		Use:   "status [harness]",
		Short: "Show harness connections to the Mindctl router",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			home, err := userHome()
			if err != nil {
				return err
			}

			if len(args) == 1 {
				candidate, ok := findHarness(args[0])
				if !ok {
					return fmt.Errorf("unknown harness %q", args[0])
				}

				state, err := candidate.State(home)
				if err != nil {
					return err
				}

				if _, err := fmt.Fprintln(command.OutOrStdout(), state); err != nil {
					return err
				}

				reportConfigError(command, settings)
				return nil
			}

			codex, err := codexState(home)
			if err != nil {
				return err
			}

			claude, err := claudeState(home)
			if err != nil {
				return err
			}

			output := tabwriter.NewWriter(command.OutOrStdout(), 0, 0, 2, ' ', 0)
			if _, err := fmt.Fprintf(output, "HARNESS\tSTATUS\ncodex\t%s\nclaude\t%s\n", codex, claude); err != nil {
				return err
			}

			if err := output.Flush(); err != nil {
				return err
			}

			reportConfigError(command, settings)
			return nil
		},
	}
}

// reportConfigError surfaces the config and providers file errors that stop
// serve from starting. Status still succeeds so harness state stays readable.
func reportConfigError(command *cobra.Command, settings *viper.Viper) {
	if _, err := readCommandCatalog(command, settings); err != nil {
		fmt.Fprintf(command.ErrOrStderr(), "\nconfig error: %v\n", err)
	}
}

func newHistoryCommand(settings *viper.Viper) *cobra.Command {
	var filter storage.HistoryFilter
	var since, until, selection string
	var options historyOptions
	command := &cobra.Command{
		Use:   "history",
		Short: "List processed requests, selected models, and responses",
		Args:  noArgs("unexpected arguments for history"),
		RunE: func(command *cobra.Command, _ []string) error {
			var err error

			filter.Since, err = parseHistoryTime("since", since)
			if err != nil {
				return err
			}

			filter.Until, err = parseHistoryTime("until", until)
			if err != nil {
				return err
			}

			if filter.Limit < 0 {
				return errors.New("limit must be nonnegative")
			}

			if !filter.Since.IsZero() && !filter.Until.IsZero() && filter.Since.After(filter.Until) {
				return errors.New("since must not be after until")
			}

			switch filter.Status {
			case "", "started", "succeeded", "failed":
			default:
				return errors.New("status must be started, succeeded, or failed")
			}

			switch selection {
			case "":
			case "explicit", "auto":
				explicit := selection == "explicit"
				filter.ExplicitModel = &explicit
			default:
				return errors.New("selection must be explicit or auto")
			}

			cfg, err := readHistoryConfig(command, settings)
			if err != nil {
				return err
			}

			db, err := openHistoryStorage(command.Context(), cfg, os.LookupEnv)
			if err != nil {
				return err
			}

			defer db.Close()

			records, err := db.ListHistory(command.Context(), filter)
			if err != nil {
				return err
			}

			return writeHistory(command.OutOrStdout(), records, options)
		},
	}

	command.Flags().StringVar(&filter.Provider, "provider", "", "filter by selected provider")
	command.Flags().StringVar(&filter.ModelID, "model", "", "filter by selected model")
	command.Flags().StringVar(&filter.ConversationID, "conversation", "", "filter by conversation, including its routing session")
	command.Flags().StringVar(&filter.Status, "status", "", "filter by attempt status")
	command.Flags().StringVar(&selection, "selection", "", "filter by model selection (explicit or auto)")
	command.Flags().StringVar(&since, "since", "", "include requests at or after an RFC3339 timestamp")
	command.Flags().StringVar(&until, "until", "", "include requests at or before an RFC3339 timestamp")
	command.Flags().IntVar(&filter.Limit, "limit", 20, "maximum requests to return (0 means all)")
	command.Flags().BoolVar(&options.Full, "full", false, "show full request and response content instead of truncating")
	command.Flags().BoolVar(&options.ResponseID, "response-id", false, "show the response ID column")
	command.Flags().BoolVar(&options.ConversationID, "conversation-id", false, "show the conversation ID column")

	return command
}

// historyOptions controls how the history table is rendered.
type historyOptions struct {
	Full           bool
	ResponseID     bool
	ConversationID bool
}

const (
	historyTruncateHeadLength = 30
	historyTruncateTailLength = 30
	historyTruncateThreshold  = historyTruncateHeadLength + historyTruncateTailLength
	historyWrapWidth          = 40
	historyCreatedLayout      = "01-02-2006 03:04:05 PM"
)

// truncateHistoryValue collapses whitespace so each value fits in one table
// cell, then keeps its head and tail unless full content was requested. JSON
// is cut only after "," or "{" or before "}"; other text is cut only between
// sentences, so the head and tail may run past their lengths to keep whole
// sentences.
func truncateHistoryValue(value string, full bool) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if full || len(runes) <= historyTruncateThreshold {
		return value
	}

	boundary := sentenceBoundary
	if isJSONValue(value) {
		boundary = jsonBoundary
	}

	headEnd := historyTruncateHeadLength
	for headEnd < len(runes) && !boundary(runes, headEnd) {
		headEnd++
	}

	tailStart := len(runes) - historyTruncateTailLength
	for tailStart > 0 && !boundary(runes, tailStart) {
		tailStart--
	}

	// Nothing but whitespace would be omitted.
	if headEnd >= tailStart || strings.TrimSpace(string(runes[headEnd:tailStart])) == "" {
		return value
	}

	head := strings.TrimRight(string(runes[:headEnd]), " ")
	tail := strings.TrimLeft(string(runes[tailStart:]), " ")

	return head + " ... " + tail
}

// sentenceBoundary reports whether index falls between two sentences, either
// just after a terminator or just after the space that follows one.
func sentenceBoundary(runes []rune, index int) bool {
	if index == 0 || index == len(runes) {
		return true
	}

	terminator := func(r rune) bool { return r == '.' || r == '!' || r == '?' }
	if terminator(runes[index-1]) && runes[index] == ' ' {
		return true
	}

	return index >= 2 && runes[index-1] == ' ' && terminator(runes[index-2])
}

// jsonBoundary reports whether index falls just after "," or "{", or just
// before "}".
func jsonBoundary(runes []rune, index int) bool {
	if index == 0 || index == len(runes) {
		return true
	}

	return runes[index-1] == ',' || runes[index-1] == '{' || runes[index] == '}'
}

// isJSONValue reports whether value is one or more JSON objects or arrays, as
// produced when several encoded history items are joined.
func isJSONValue(value string) bool {
	if !strings.HasPrefix(value, "{") && !strings.HasPrefix(value, "[") {
		return false
	}

	decoder := json.NewDecoder(strings.NewReader(value))
	for {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err == io.EOF {
			return true
		} else if err != nil {
			return false
		}
	}
}

// wrapHistoryValue breaks a single-line value into lines of at most width
// runes, splitting at spaces and only breaking words longer than width.
func wrapHistoryValue(value string, width int) string {
	var lines []string
	var line []rune
	for _, word := range strings.Fields(value) {
		runes := []rune(word)
		for len(runes) > 0 {
			if len(line) > 0 && len(line)+1+len(runes) <= width {
				line = append(append(line, ' '), runes...)
				break
			}

			if len(line) > 0 {
				lines = append(lines, string(line))
			}

			size := min(len(runes), width)
			line, runes = slices.Clone(runes[:size]), runes[size:]
		}
	}

	if len(line) > 0 {
		lines = append(lines, string(line))
	}

	return strings.Join(lines, "\n")
}

func parseHistoryTime(name, value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}

	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse --%s as RFC3339: %w", name, err)
	}

	return parsed, nil
}

func readHistoryConfig(command *cobra.Command, settings *viper.Viper) (config.Config, error) {
	path, err := selectedConfigPath(command, settings)
	if err != nil {
		return config.Config{}, err
	}

	cfg, _, err := config.ReadSynced(path)
	return cfg, err
}

func openHistoryStorage(
	ctx context.Context,
	cfg config.Config,
	getenv func(string) (string, bool),
) (*sqlite.DB, error) {
	keys := make(map[string][]byte, len(cfg.Encryption.Keys))
	defer func() {
		for _, key := range keys {
			clear(key)
		}
	}()
	for id, environmentName := range cfg.Encryption.Keys {
		value, exists := getenv(environmentName)
		if !exists || value == "" {
			return nil, fmt.Errorf("encryption key environment variable %s is not set", environmentName)
		}

		decoded, err := base64.StdEncoding.DecodeString(value)
		if err != nil || len(decoded) != 32 {
			return nil, errors.New("invalid encryption key")
		}

		keys[id] = decoded
	}

	keyring, err := contentcrypto.New(cfg.Encryption.ActiveKeyID, keys)
	if err != nil {
		return nil, err
	}

	return sqlite.Open(ctx, sqlite.Options{Path: cfg.SQLite.Path, Keyring: keyring})
}

func writeHistory(output io.Writer, records []storage.HistoryRecord, options historyOptions) error {
	header := []string{"CREATED"}
	if options.ResponseID {
		header = append(header, "RESPONSE ID")
	}
	if options.ConversationID {
		header = append(header, "CONVERSATION ID")
	}

	header = append(header, "STATUS", "USER-SPECIFIED", "MODEL", "TIER", "ATTEMPT", "REQUEST", "RESPONSE")

	groups := make([][][]string, 0, len(records))
	for _, record := range records {
		request := "[not retained]"
		if record.RequestContentRetained {
			var err error
			request, err = historyItems("request", record.Request, options.Full)
			if err != nil {
				return err
			}
		}
		request = wrapHistoryValue(request, historyWrapWidth)
		// Timestamps are stored in UTC; the display layout carries no zone,
		// so show them in local time.
		columns := []string{record.CreatedAt.Local().Format(historyCreatedLayout)}
		if options.ResponseID {
			columns = append(columns, record.ResponseID)
		}
		if options.ConversationID {
			columns = append(columns, record.ConversationID)
		}

		columns = append(columns, record.Status, historyUserSpecified(record.ExplicitModel))
		if len(record.Attempts) == 0 {
			groups = append(groups, [][]string{append(columns, "-", "-", "-", request, "-")})
			continue
		}

		rows := make([][]string, 0, len(record.Attempts))
		for index, attempt := range record.Attempts {
			// Later attempts belong to the same request, so only the first row
			// repeats the request columns.
			if index > 0 {
				columns, request = make([]string, len(columns)), ""
			}

			response, err := historyAttemptResponse(attempt, options.Full)
			if err != nil {
				return err
			}

			rows = append(rows, append(
				slices.Clone(columns),
				attempt.Provider+"/"+attempt.ModelID,
				attempt.Tier.String(),
				attempt.Status,
				request,
				wrapHistoryValue(response, historyWrapWidth),
			))
		}
		groups = append(groups, rows)
	}

	return writeBoxTable(output, header, groups, "USER-SPECIFIED")
}

// writeBoxTable renders a bordered table. Each group is a set of rows that
// belong together; groups are separated by a horizontal rule. Cells containing
// newlines span multiple lines, and the row grows to its tallest cell. Headers
// are centered, as are the cells of any column named in centered.
func writeBoxTable(output io.Writer, header []string, groups [][][]string, centered ...string) error {
	writer := table.NewWriter()
	writer.SetStyle(table.StyleLight)
	headerRow := make(table.Row, len(header))
	columns := make([]table.ColumnConfig, len(header))
	for index, cell := range header {
		headerRow[index] = cell
		columns[index] = table.ColumnConfig{Number: index + 1, AlignHeader: text.AlignCenter}
		if slices.Contains(centered, cell) {
			columns[index].Align = text.AlignCenter
		}
	}

	writer.AppendHeader(headerRow)
	writer.SetColumnConfigs(columns)
	for index, rows := range groups {
		if index > 0 {
			writer.AppendSeparator()
		}

		for _, row := range rows {
			cells := make(table.Row, len(row))
			for cellIndex, cell := range row {
				cells[cellIndex] = cell
			}
			writer.AppendRow(cells)
		}
	}

	_, err := io.WriteString(output, writer.Render()+"\n")
	return err
}

// historyUserSpecified shows a checkmark when the client named the model. Auto
// routed requests, and requests recorded before selection was tracked, are
// left blank.
func historyUserSpecified(explicit *bool) string {
	if explicit != nil && *explicit {
		return "✓"
	}
	return ""
}

func historyAttemptResponse(attempt storage.HistoryAttempt, full bool) (string, error) {
	switch {
	case attempt.Status == "started":
		return "[pending]", nil
	case !attempt.ContentRetained:
		return "[not retained]", nil
	case attempt.Result != nil:
		return historyItems("response", attempt.Result.Output, full)
	default:
		return "error: " + truncateHistoryValue(string(attempt.Error), full), nil
	}
}

func historyItems(label string, items []inference.Item, full bool) (string, error) {
	if len(items) == 0 {
		return "[empty]", nil
	}

	values := make([]string, 0, len(items))
	for _, item := range items {
		value := item.Text
		if value == "" {
			encoded, err := json.Marshal(item)
			if err != nil {
				return "", fmt.Errorf("encode history %s: %w", label, err)
			}

			value, err = stripHistorySignatures(encoded)
			if err != nil {
				return "", fmt.Errorf("encode history %s: %w", label, err)
			}
		}

		values = append(values, strings.Join(strings.Fields(value), " "))
	}

	joined := strings.Join(values, " ")
	if full || len(values) < 3 || utf8.RuneCountInString(joined) <= historyTruncateThreshold {
		return joined, nil
	}

	headEnd := 1
	headLength := utf8.RuneCountInString(values[0])
	for headEnd < len(values)-1 {
		nextLength := 1 + utf8.RuneCountInString(values[headEnd])
		if headLength+nextLength > historyTruncateHeadLength {
			break
		}
		headLength += nextLength
		headEnd++
	}

	tailStart := len(values) - 1
	tailLength := utf8.RuneCountInString(values[tailStart])
	for tailStart > headEnd+1 {
		previousLength := 1 + utf8.RuneCountInString(values[tailStart-1])
		if tailLength+previousLength > historyTruncateTailLength {
			break
		}
		tailLength += previousLength
		tailStart--
	}

	if headEnd >= tailStart {
		return joined, nil
	}

	return strings.Join(values[:headEnd], " ") + " ... " + strings.Join(values[tailStart:], " "), nil
}

// stripHistorySignatures removes signature fields, such as an Anthropic
// thinking block's "signature" or a Gemini part's "thoughtSignature", at any
// depth of an encoded item. They are opaque provider tokens that only crowd
// the history table. Values without a signature are returned unchanged.
func stripHistorySignatures(encoded []byte) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}

	if !removeHistorySignatures(value) {
		return string(encoded), nil
	}

	stripped, err := json.Marshal(value)
	if err != nil {
		return "", err
	}

	return string(stripped), nil
}

// removeHistorySignatures deletes signature keys from value in place and
// reports whether any were removed.
func removeHistorySignatures(value any) bool {
	removed := false
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if strings.HasSuffix(strings.ToLower(key), "signature") {
				delete(value, key)
				removed = true
				continue
			}

			removed = removeHistorySignatures(child) || removed
		}
	case []any:
		for _, child := range value {
			removed = removeHistorySignatures(child) || removed
		}
	}

	return removed
}

func selectedConfigPath(command *cobra.Command, settings *viper.Viper) (string, error) {
	path := settings.GetString("config")
	if command.Root().PersistentFlags().Changed("config") {
		return path, nil
	}

	candidate, err := userConfigPath()
	if err != nil {
		return "", err
	}

	if _, err := os.Stat(candidate); err == nil {
		return candidate, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect user config: %w", err)
	}

	return path, nil
}

func newModelCommand(settings *viper.Viper) *cobra.Command {
	modelCommand := &cobra.Command{
		Use:   "model",
		Short: "List and update routable models",
		Args:  noArgs("unexpected arguments for model"),
	}

	var all bool
	listCommand := &cobra.Command{
		Use:   "list",
		Short: "List enabled models grouped by provider",
		Args:  noArgs("unexpected arguments for model list"),
		RunE: func(command *cobra.Command, _ []string) error {
			cfg, err := readCommandCatalog(command, settings)
			if err != nil {
				return err
			}
			return writeModelList(command.OutOrStdout(), cfg, all)
		},
	}

	listCommand.Flags().BoolVar(&all, "all", false, "display enabled and disabled models")
	modelCommand.AddCommand(
		listCommand,
		newModelToggleCommand(settings, "enable", true),
		newModelToggleCommand(settings, "disable", false),
	)
	modelCommand.RunE = listCommand.RunE

	return modelCommand
}

func newModelToggleCommand(settings *viper.Viper, action string, enabled bool) *cobra.Command {
	return &cobra.Command{
		Use:   action + " <provider[.model]>",
		Short: action + " one model or every model for a provider",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			cfg, err := readCatalog(command, settings)
			if err != nil {
				return err
			}

			statePath, err := config.ProvidersPath()
			if err != nil {
				return err
			}

			providerID, modelID, hasModel := strings.Cut(args[0], ".")
			if providerID == "" || (hasModel && modelID == "") {
				return errors.New("model target must use provider or provider.model form")
			}

			if hasModel {
				return config.SetModelEnabled(statePath, cfg, providerID, modelID, enabled)
			}

			return config.SetProviderEnabled(statePath, cfg, providerID, enabled)
		},
	}
}

func newProviderListCommand(settings *viper.Viper) *cobra.Command {
	var all bool
	listCommand := &cobra.Command{
		Use:   "list",
		Short: "List enabled providers",
		Args:  noArgs("unexpected arguments for provider list"),
		RunE: func(command *cobra.Command, _ []string) error {
			cfg, err := readCommandCatalog(command, settings)
			if err != nil {
				return err
			}

			return writeProviderList(command.OutOrStdout(), cfg, all)
		},
	}

	listCommand.Flags().BoolVar(&all, "all", false, "display enabled and disabled providers")

	return listCommand
}

func newProviderCommand(settings *viper.Viper) *cobra.Command {
	providerCommand := &cobra.Command{
		Use:   "provider",
		Short: "Enable or disable all models for a provider",
		Args:  noArgs("unexpected arguments for provider"),
	}
	listCommand := newProviderListCommand(settings)
	providerCommand.AddCommand(listCommand)
	for _, option := range []struct {
		action  string
		enabled bool
	}{{"enable", true}, {"disable", false}} {
		action, enabled := option.action, option.enabled
		providerCommand.AddCommand(&cobra.Command{
			Use:   action + " <provider>",
			Short: action + " every model for a provider",
			Args:  cobra.ExactArgs(1),
			RunE: func(command *cobra.Command, args []string) error {
				cfg, err := readCatalog(command, settings)
				if err != nil {
					return err
				}

				statePath, err := config.ProvidersPath()
				if err != nil {
					return err
				}

				return config.SetProviderEnabled(statePath, cfg, args[0], enabled)
			},
		})
	}

	providerCommand.RunE = listCommand.RunE
	return providerCommand
}

func readCatalog(command *cobra.Command, settings *viper.Viper) (config.Config, error) {
	path, err := selectedConfigPath(command, settings)
	if err != nil {
		return config.Config{}, err
	}

	cfg, err := config.Read(path)
	if err != nil {
		return config.Config{}, err
	}

	if err := cfg.ValidateCatalog(); err != nil {
		return config.Config{}, err
	}

	return cfg, nil
}

func readCommandCatalog(command *cobra.Command, settings *viper.Viper) (config.Config, error) {
	cfg, err := readCatalog(command, settings)
	if err != nil {
		return config.Config{}, err
	}

	statePath, err := config.ProvidersPath()
	if err != nil {
		return config.Config{}, err
	}

	if err := config.ApplyProvidersFile(statePath, &cfg); err != nil {
		return config.Config{}, err
	}

	return cfg, nil
}

func writeModelList(output io.Writer, cfg config.Config, all bool) error {
	for _, provider := range cfg.Providers {
		models := make([]config.ModelConfig, 0)
		for _, model := range cfg.Models {
			if model.Provider == provider.ID && (all || model.Available) {
				models = append(models, model)
			}
		}

		if len(models) == 0 {
			continue
		}

		if _, err := fmt.Fprintln(output, provider.ID); err != nil {
			return err
		}

		for _, model := range models {
			status := ""
			if all {
				status = " (disabled)"
				if model.Available {
					status = " (enabled)"
				}
			}

			if _, err := fmt.Fprintf(output, "  %s%s\n", model.ID, status); err != nil {
				return err
			}
		}
	}

	return nil
}

func writeProviderList(output io.Writer, cfg config.Config, all bool) error {
	for _, provider := range cfg.Providers {
		enabled := false
		for _, model := range cfg.Models {
			if model.Provider == provider.ID && model.Available {
				enabled = true
				break
			}
		}

		if !all && !enabled {
			continue
		}

		status := ""
		if all {
			status = " (disabled)"
			if enabled {
				status = " (enabled)"
			}
		}

		if _, err := fmt.Fprintf(output, "%s%s\n", provider.ID, status); err != nil {
			return err
		}
	}
	return nil
}

func newConfigCommand(settings *viper.Viper) *cobra.Command {
	configCommand := &cobra.Command{
		Use:   "config",
		Short: "Read and update the user configuration",
		Args:  noArgs("unexpected arguments for config"),
	}
	listCommand := &cobra.Command{
		Use:   "list",
		Short: "Display the user configuration",
		Args:  noArgs("unexpected arguments for config list"),
		RunE: func(command *cobra.Command, _ []string) error {
			document, err := readUserConfig()
			if err != nil {
				return err
			}
			body, err := marshalConfig(document)
			if err != nil {
				return fmt.Errorf("format config: %w", err)
			}
			_, err = command.OutOrStdout().Write(body)
			return err
		},
	}
	configCommand.AddCommand(
		listCommand,
		&cobra.Command{
			Use:   "sync",
			Short: "Keep the settings that a managing service sends, read as JSON from standard input",
			Long: "Keep the settings that a managing service sends, read as JSON from standard input: an object\n" +
				"with revision and settings. They go over those in the configuration file, which stays as it is.\n" +
				"A running gateway applies them within seconds, without a restart. mindctl report says which\n" +
				"revision is in force, or why it was refused.",
			Args: noArgs("unexpected arguments for config sync"),
			RunE: func(command *cobra.Command, _ []string) error {
				path, err := selectedConfigPath(command, settings)
				if err != nil {
					return err
				}
				synced, err := config.SyncSettings(path, command.InOrStdin())
				if err != nil {
					return err
				}
				if synced.Error != "" {
					return fmt.Errorf("settings %s were refused: %s", synced.Revision, synced.Error)
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "get <group>.<name>",
			Short: "Display one user configuration value",
			Args:  cobra.ExactArgs(1),
			RunE: func(command *cobra.Command, args []string) error {
				document, err := readUserConfig()
				if err != nil {
					return err
				}

				value, err := configValue(document, args[0])
				if err != nil {
					return err
				}

				body, err := marshalConfig(value)
				if err != nil {
					return fmt.Errorf("format config value: %w", err)
				}

				_, err = command.OutOrStdout().Write(body)
				return err
			},
		},
		&cobra.Command{
			Use:   "set <group>.<name> <value>",
			Short: "Set one user configuration value",
			Args:  cobra.ExactArgs(2),
			RunE: func(_ *cobra.Command, args []string) error {
				path, err := userConfigPath()
				if err != nil {
					return err
				}

				document, err := readConfig(path)
				if err != nil {
					return err
				}

				value, err := parseConfigValue(args[1])
				if err != nil {
					return err
				}

				if err := setConfigValue(document, args[0], value); err != nil {
					return err
				}

				return writeConfig(path, document)
			},
		},
	)

	configCommand.RunE = listCommand.RunE
	return configCommand
}

func userConfigPath() (string, error) {
	configHome, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}

	return filepath.Join(configHome, "mindctl", "config.yaml"), nil
}

func readUserConfig() (*yaml.Node, error) {
	path, err := userConfigPath()
	if err != nil {
		return nil, err
	}

	return readConfig(path)
}

func readConfig(path string) (*yaml.Node, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open config: %w", err)
	}
	defer file.Close()

	decoder := yaml.NewDecoder(file)
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}

	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("decode config: %w", err)
		}
		return nil, errors.New("decode config: multiple YAML documents are not allowed")
	}

	return &document, nil
}

func configValue(document *yaml.Node, dottedPath string) (*yaml.Node, error) {
	parts := strings.Split(dottedPath, ".")
	if len(parts) < 2 || strings.Contains(dottedPath, "..") || strings.HasPrefix(dottedPath, ".") || strings.HasSuffix(dottedPath, ".") {
		return nil, errors.New("config key must use group.name form")
	}

	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("config root must be a mapping")
	}

	current := document.Content[0]
	for _, part := range parts {
		if current.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("config key %q is not a group", strings.Join(parts[:len(parts)-1], "."))
		}

		var next *yaml.Node
		for index := 0; index < len(current.Content); index += 2 {
			if current.Content[index].Value == part {
				next = current.Content[index+1]
				break
			}
		}

		if next == nil {
			return nil, fmt.Errorf("config key %q was not found", dottedPath)
		}
		current = next
	}

	return current, nil
}

func parseConfigValue(raw string) (*yaml.Node, error) {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &document); err != nil {
		return nil, fmt.Errorf("parse config value: %w", err)
	}

	if len(document.Content) != 1 {
		return nil, errors.New("parse config value: must be a single YAML document")
	}

	if document.Content[0].Kind != yaml.ScalarNode {
		return nil, errors.New("config value must be a YAML scalar")
	}

	return document.Content[0], nil
}

func setConfigValue(document *yaml.Node, dottedPath string, value *yaml.Node) error {
	parts := strings.Split(dottedPath, ".")
	if len(parts) < 2 || strings.Contains(dottedPath, "..") || strings.HasPrefix(dottedPath, ".") || strings.HasSuffix(dottedPath, ".") {
		return errors.New("config key must use group.name form")
	}

	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return errors.New("config root must be a mapping")
	}

	current := document.Content[0]
	for _, part := range parts[:len(parts)-1] {
		var next *yaml.Node
		for index := 0; index < len(current.Content); index += 2 {
			if current.Content[index].Value == part {
				next = current.Content[index+1]
				break
			}
		}

		if next == nil {
			next = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			current.Content = append(current.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: part}, next)
		}

		if next.Kind != yaml.MappingNode {
			return fmt.Errorf("config key %q is not a group", part)
		}

		current = next
	}

	name := parts[len(parts)-1]
	for index := 0; index < len(current.Content); index += 2 {
		if current.Content[index].Value == name {
			current.Content[index+1] = value
			return nil
		}
	}

	current.Content = append(current.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}, value)
	return nil
}

func writeConfig(path string, document *yaml.Node) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect config: %w", err)
	}

	body, err := marshalConfig(document)
	if err != nil {
		return fmt.Errorf("format config: %w", err)
	}

	temporary, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return fmt.Errorf("create temporary config: %w", err)
	}

	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(info.Mode().Perm()); err != nil {
		temporary.Close()
		return fmt.Errorf("set temporary config permissions: %w", err)
	}

	if _, err := temporary.Write(body); err != nil {
		temporary.Close()
		return fmt.Errorf("write temporary config: %w", err)
	}

	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary config: %w", err)
	}

	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}

	return nil
}

func marshalConfig(value any) ([]byte, error) {
	var body strings.Builder
	encoder := yaml.NewEncoder(&body)
	encoder.SetIndent(2)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}

	if err := encoder.Close(); err != nil {
		return nil, err
	}

	return []byte(body.String()), nil
}

func noArgs(message string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) == 0 {
			return nil
		}

		return errors.New(message)
	}
}

func runGateway(ctx context.Context, path string, stderr io.Writer, debugChanged, debugFlag bool, homeJWT string, homeDisableCluster bool) (err error) {
	cfg, synced, err := loadGatewayConfig(path)
	if err != nil {
		return err
	}
	if cfg.OAuth.AuthDir == "" {
		cfg.OAuth.AuthDir, err = config.DefaultAuthDir()
		if err != nil {
			return err
		}
	}
	if homeJWT != "" {
		cfg.Home.JWT = homeJWT
	}
	if homeDisableCluster {
		cfg.Home.DisableClusterDiscovery = true
	}

	cfg.Debug, err = resolveDebug(cfg.Debug, debugChanged, debugFlag, os.LookupEnv)
	if err != nil {
		return err
	}

	cfg.DebugBodies, err = resolveDebugBodies(cfg.DebugBodies, os.LookupEnv)
	if err != nil {
		return err
	}

	cfg.Version = version
	application, err := app.New(ctx, cfg)
	if err != nil {
		return err
	}

	defer func() {
		if closeErr := application.Close(); closeErr != nil {
			err = errors.Join(err, errors.New("close application resources failed"))
		}
	}()

	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return errors.New("listen on configured address failed")
	}

	defer listener.Close()

	prefix := "mindctl: "
	if cfg.ComputerID != "" {
		prefix = "mindctl[" + cfg.ComputerID + "]: "
	}
	logger := log.New(stderr, prefix, 0)
	if cfg.SQLite.Retention == 0 {
		logger.Print("raw-content retention=unlimited; disk usage can grow without bound; review storage and governance requirements")
	} else {
		logger.Printf("raw-content retention=%s", cfg.SQLite.Retention)
	}

	switch compressionErr := application.CompressionError(); {
	case !cfg.Compression.EnabledValue():
		logger.Print("compression=off")
	case compressionErr != nil && cfg.Compression.Required():
		logger.Printf("compression failed to start, so requests will fail with 503: %v; fix it or remove compression.enabled: true, then restart", compressionErr)
	case compressionErr != nil:
		logger.Printf("warning: compression failed to start, so requests are sent uncompressed: %v; restart to try again", compressionErr)
	default:
		logger.Printf("compression=on; mode=%s", cfg.Compression.ModeValue())
	}

	if limits := cfg.ContextManager.Limits(); cfg.ContextManager.EnabledByDefault() {
		logger.Printf("context manager=on; tool results from %d tokens are stored encrypted for %s and shortened for connected agents; disabled clients=%d",
			limits.ThresholdTokens, limits.Retention, len(cfg.ContextManager.DisabledClients))
	} else {
		logger.Print("context manager=off")
	}

	reconcile := func(cfg config.Config) {
		if home, err := userHome(); err == nil && servesHarnesses(listener.Addr().String()) {
			for _, line := range reconcileContextManager(home, cfg.ContextManager) {
				logger.Print(line)
			}
		}
	}
	reconcile(cfg)
	if synced.Revision != "" || synced.Error != "" {
		logger.Print(describeSynced(synced))
	}
	application.WatchSettings(path, synced, func(cfg config.Config, synced config.SyncedSettings) {
		logger.Print(describeSynced(synced))
		reconcile(cfg)
	})

	logger.Printf("listening on %s", listener.Addr())
	server := &http.Server{
		Handler: application.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute,
		// HTTP internals can include peer-controlled data in diagnostics.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	server.RegisterOnShutdown(application.EndStreams)
	application.Listening(listener.Addr().String())
	application.RunRelay(logger.Printf)
	application.RunCursorUsage(logger.Printf)

	// Let streamed responses finish; systemd kills the service after 90 seconds.
	return serve(ctx, server, listener, 60*time.Second)
}

func resolveDebug(
	configured bool,
	flagChanged bool,
	flagValue bool,
	getenv func(string) (string, bool),
) (bool, error) {
	if flagChanged {
		return flagValue, nil
	}

	value, exists := getenv("MINDCTL_DEBUG")
	if !exists {
		return configured, nil
	}

	enabled, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("parse MINDCTL_DEBUG: %w", err)
	}

	return enabled, nil
}

func resolveDebugBodies(configured bool, getenv func(string) (string, bool)) (bool, error) {
	value, exists := getenv("MINDCTL_DEBUG_BODIES")
	if !exists {
		return configured, nil
	}

	enabled, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("parse MINDCTL_DEBUG_BODIES: %w", err)
	}

	return enabled, nil
}

func loadGatewayConfig(path string) (config.Config, config.SyncedSettings, error) {
	fail := func(err error) (config.Config, config.SyncedSettings, error) {
		return config.Config{}, config.SyncedSettings{}, err
	}
	cfg, synced, err := config.ReadSynced(path)
	if err != nil {
		return fail(err)
	}
	if err := cfg.Validate(os.LookupEnv); err != nil {
		return fail(err)
	}

	statePath, err := config.ProvidersPath()
	if err != nil {
		return fail(err)
	}

	if err := config.ApplyProvidersFile(statePath, &cfg); err != nil {
		return fail(err)
	}

	return cfg, synced, nil
}

// describeSynced says what a running router made of the settings it was sent.
func describeSynced(synced config.SyncedSettings) string {
	if synced.Error != "" {
		return fmt.Sprintf("warning: synced settings %s were refused: %s", synced.Revision, synced.Error)
	}
	return fmt.Sprintf("synced settings %s are in force", synced.Revision)
}

// serve waits for both shutdown and Serve to finish before the app is closed.
func serve(ctx context.Context, server *http.Server, listener net.Listener, timeout time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	var serveErr error
	var terminated bool
	select {
	case serveErr = <-done:
		terminated = true
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	shutdownErr := server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		// Shutdown does not interrupt active connections when its deadline expires.
		_ = server.Close()
	}
	if !terminated {
		serveErr = <-done
	}
	var errs []error
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		errs = append(errs, errors.New("HTTP serve failed"))
	}
	if shutdownErr != nil {
		errs = append(errs, errors.New("HTTP graceful shutdown failed"))
	}
	return errors.Join(errs...)
}
