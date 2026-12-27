package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/woodleighschool/onomazo/internal/app"
	"github.com/woodleighschool/onomazo/internal/config"
	"github.com/woodleighschool/onomazo/internal/state"
)

type cli struct {
	configPaths []string
	output      *commandOutput
}

func newRootCommand() (*cobra.Command, *commandOutput) {
	c := &cli{output: &commandOutput{}}
	command := &cobra.Command{
		Use:           "onomazo",
		Short:         "Reconcile managed device names",
		Version:       version,
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return command.Help()
		},
	}
	output := c.output
	command.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		return output.start(cmd)
	}
	command.SetVersionTemplate("{{.Name}} {{.Version}}\n")
	command.PersistentFlags().Bool("no-progress", false, "Disable terminal progress")
	command.PersistentFlags().StringArrayVar(
		&c.configPaths,
		"config",
		defaultConfigPaths(),
		"path to a YAML configuration file; may be repeated in overlay order",
	)
	command.AddCommand(
		c.validateCommand(),
		c.reconciliationCommand(false),
		c.reconciliationCommand(true),
		c.retryCommand(),
		c.runCommand(),
		newSchemaCommand(),
		newVersionCommand(),
	)
	return command, output
}

func defaultConfigPaths() []string {
	info, err := os.Stat("config.yaml")
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	return []string{"config.yaml"}
}

func (c *cli) validateCommand() *cobra.Command {
	var jsonOutput bool
	command := &cobra.Command{
		Use:   "validate",
		Short: "Validate configuration and naming expressions",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if _, err := c.loadConfig(command); err != nil {
				return err
			}
			if jsonOutput {
				return json.NewEncoder(command.OutOrStdout()).Encode(struct {
					Valid bool `json:"valid"`
				}{true})
			}
			_, err := fmt.Fprintln(command.OutOrStdout(), newTextStyle(command.OutOrStdout()).result("✓", color.FgHiGreen, "Configuration"), "valid")
			return err
		},
	}
	command.Flags().BoolVar(&jsonOutput, "json", false, "Write the validation result as JSON")
	return command
}

func (c *cli) reconciliationCommand(apply bool) *cobra.Command {
	options := reportOptions{apply: apply}
	name, description := "plan", "Fetch complete snapshots and print a read-only reconciliation plan"
	if apply {
		name, description = "apply", "Apply one reconciliation cycle and print its result"
	}
	command := &cobra.Command{
		Use:   name,
		Short: description,
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			cfg, err := c.loadConfig(command)
			if err != nil {
				return err
			}
			mode := app.BuildReadOnly
			if apply {
				mode = app.BuildApply
			}
			service, err := app.Build(cfg, mode, c.output.logger)
			if err != nil {
				return fmt.Errorf("start service: %w", err)
			}
			results, reconcileErr := service.Reconcile(command.Context(), apply)
			closeErr := service.Close()
			c.output.stop()
			if results == nil {
				return errors.Join(reconcileErr, closeErr)
			}
			if err := writeReport(command.OutOrStdout(), options, results, errors.Join(reconcileErr, closeErr)); err != nil {
				return errors.Join(reconcileErr, closeErr, err)
			}
			if reconcileErr != nil {
				return errors.Join(&reportError{command: name, cause: reconcileErr}, closeErr)
			}
			return closeErr
		},
	}
	command.Flags().BoolVarP(&options.verbose, "verbose", "v", false, "Show all devices, rules, users and submission attempts")
	command.Flags().BoolVar(&options.json, "json", false, "Write the final report as JSON")
	return command
}

func (c *cli) retryCommand() *cobra.Command {
	var jsonOutput bool
	command := &cobra.Command{
		Use:   "retry SOURCE/NAMESPACE/ID",
		Short: "Allow a failed rename to retry on the next apply or run",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			device := args[0]
			parts := strings.Split(device, "/")
			if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
				return errors.New("use the source/namespace/id from the failed rename")
			}
			cfg, err := c.loadConfig(cmd)
			if err != nil {
				return err
			}
			if cfg.State.Type != "file" {
				return errors.New("retry requires file state")
			}
			store, err := state.NewLockedFileStore(cfg.State.Path)
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, store.Close()) }()
			ledger, err := state.Open(store)
			if err != nil {
				return err
			}
			if err := ledger.ResetFailed(state.Key{Source: parts[0], Namespace: parts[1], DeviceID: parts[2]}); err != nil {
				return fmt.Errorf("%s: %w", humanText(device), err)
			}
			out := cmd.OutOrStdout()
			if jsonOutput {
				return json.NewEncoder(out).Encode(map[string]string{"device": device, "status": "eligible"})
			}
			_, err = fmt.Fprintln(out, newTextStyle(out).result("✓", color.FgHiGreen, humanText(device)), "eligible on the next cycle")
			return err
		},
	}
	command.Flags().BoolVar(&jsonOutput, "json", false, "Write the retry result as JSON")
	return command
}

func (c *cli) runCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "run",
		Short: "Reconcile immediately, then continue at the configured interval",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			cfg, err := c.loadConfig(command)
			if err != nil {
				return err
			}
			service, err := app.Build(cfg, app.BuildApply, c.output.logger)
			if err != nil {
				return fmt.Errorf("start service: %w", err)
			}
			c.output.logger.Info("Service started", "version", version)
			runLoop(command.Context(), cfg.Reconcile.PollInterval.Duration, service, c.output.logger)
			return service.Close()
		},
	}
	command.Flags().StringVar(&c.output.level, "log-level", "info", "Override the configured log level: debug, info, warn or error")
	return command
}

func newSchemaCommand() *cobra.Command {
	var outputPath string
	command := &cobra.Command{
		Use:   "schema",
		Short: "Generate the JSON Schema used by YAML editors",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			document, err := config.JSONSchemaDocument()
			if err != nil {
				return fmt.Errorf("generate config schema: %w", err)
			}
			if outputPath == "-" {
				_, err = command.OutOrStdout().Write(document)
				return err
			}
			if err := os.WriteFile(outputPath, document, 0o644); err != nil {
				return fmt.Errorf("write config schema: %w", err)
			}
			return nil
		},
	}
	command.Flags().StringVar(&outputPath, "output-file", "-", "schema output path, or - for stdout")
	return command
}

func newVersionCommand() *cobra.Command {
	var jsonOutput bool
	command := &cobra.Command{
		Use: "version", Short: "Print build information", Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			out := command.OutOrStdout()
			if jsonOutput {
				return json.NewEncoder(out).Encode(map[string]string{"version": version, "commit": commit, "date": date})
			}
			_, err := fmt.Fprintf(out, "onomazo %s (commit %s, built %s)\n", version, commit, date)
			return err
		},
	}
	command.Flags().BoolVar(&jsonOutput, "json", false, "Write one JSON report")
	return command
}

func (c *cli) loadConfig(command *cobra.Command) (*config.Config, error) {
	cfg, err := config.Load(c.configPaths...)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if c.output.daemon && !command.Flags().Changed("log-level") {
		c.output.threshold.Set(cfg.ParsedLevel)
	}
	c.output.logger.DebugContext(command.Context(), "Loading application")
	return cfg, nil
}
