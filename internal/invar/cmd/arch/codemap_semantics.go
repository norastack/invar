package arch

import (
	"encoding/json"
	"fmt"
	"os"

	cmdutil "github.com/norastack/invar/internal/invar/cmd/util"
	"github.com/norastack/invar/pkg/engine"
	"github.com/norastack/invar/pkg/report"
	"github.com/spf13/cobra"
)

func semanticCommands(f cmdutil.Factory, streams cmdutil.IOStreams) *cobra.Command {
	var id string
	var limit int
	root := &cobra.Command{Use: "semantics", Short: "Coordinate evidence-backed explanations with the current IDE session"}
	plan := &cobra.Command{Use: "plan", Short: "List pending targets or source locations for one ID", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		p, err := engine.PlanSemantics(c.Context(), f.WorkDir(), id, limit)
		if err != nil {
			return err
		}
		return json.NewEncoder(streams.Out).Encode(p)
	}}
	plan.Flags().StringVar(&id, "id", "", "exact handler ID for evidence lookup")
	plan.Flags().IntVar(&limit, "limit", 12, "maximum tasks or source locations (1–100)")
	check := &cobra.Command{Use: "check", Short: "Read-only coverage gate for a checked snapshot", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		p, err := engine.PlanSemantics(c.Context(), f.WorkDir(), "", 1)
		if err != nil {
			return err
		}
		fmt.Fprintf(streams.Out, "Business semantics: %d/%d ready, %d pending\n", p.Ready, p.Total, p.Pending)
		if p.Pending > 0 {
			return &cmdutil.ExitError{Code: report.ExitViolation, Msg: "current session must finish invar codemap semantics plan; no model is launched by the CLI"}
		}
		return nil
	}}
	apply := &cobra.Command{Use: "apply", Short: "Validate and merge one host session response from stdin", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		reader := streams.In
		if reader == nil {
			reader = os.Stdin
		}
		result, err := engine.ApplySemantics(c.Context(), f.WorkDir(), reader)
		if err != nil {
			return err
		}
		return json.NewEncoder(streams.Out).Encode(result)
	}}
	root.AddCommand(plan, check, apply)
	return root
}
