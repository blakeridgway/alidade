package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/config"

	alidadev1alpha1 "github.com/blakeridgway/alidade/api/v1alpha1"
	"github.com/blakeridgway/alidade/internal/attribution"
	"github.com/blakeridgway/alidade/internal/costclient"
	"github.com/blakeridgway/alidade/internal/report"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func versionString() string {
	return fmt.Sprintf("alidade %s (commit %s, built %s)", version, commit, date)
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version, commit, and build date",
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), versionString())
		},
	}
}

func main() {
	root := &cobra.Command{
		Use:   "alidade",
		Short: "Take an accurate bearing on Kubernetes cost and capacity.",
	}

	root.AddCommand(
		newVersionCmd(),
		newReportCmd(),
		newCostCmd(),
		newTTLCmd(),
	)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func newClient() (ctrlclient.Client, error) {
	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(alidadev1alpha1.AddToScheme(scheme))
	return ctrlclient.New(config.GetConfigOrDie(), ctrlclient.Options{Scheme: scheme})
}

func newReportCmd() *cobra.Command {
	var namespace string

	cmd := &cobra.Command{
		Use:   "report",
		Short: "Report rightsizing recommendations",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}

			var list alidadev1alpha1.RightsizingRecommendationList
			opts := []ctrlclient.ListOption{}
			if namespace != "" {
				opts = append(opts, ctrlclient.InNamespace(namespace))
			}
			if err := c.List(context.Background(), &list, opts...); err != nil {
				return err
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAMESPACE\tWORKLOAD\tCURRENT CPU\tRECOMMENDED CPU\tSAVINGS/MO")
			for _, rec := range list.Items {
				fmt.Fprintf(w, "%s\t%s\t%dm\t%dm\t%s\n",
					rec.Spec.Target.Namespace,
					rec.Spec.Target.Name,
					rec.Spec.Current.CPUMilli,
					rec.Spec.Recommended.CPUMilli,
					rec.Spec.EstimatedMonthlySavings,
				)
			}
			return w.Flush()
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "namespace to report on")
	return cmd
}

func newCostCmd() *cobra.Command {
	var ingestURL, policyName string
	var window time.Duration

	cmd := &cobra.Command{
		Use:   "cost",
		Short: "Show monthly cost allocated by namespace",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			ctx := context.Background()

			endpoint := ingestURL
			if endpoint == "" {
				var policy alidadev1alpha1.CostPolicy
				if err := c.Get(ctx, ctrlclient.ObjectKey{Name: policyName}, &policy); err != nil {
					return fmt.Errorf("no --ingest and cannot read CostPolicy %q: %w", policyName, err)
				}
				endpoint = policy.Spec.IngestEndpoint
				if window == 0 && policy.Spec.LookbackWindow.Duration > 0 {
					window = policy.Spec.LookbackWindow.Duration
				}
			}
			if endpoint == "" {
				return fmt.Errorf("CostPolicy %q has no ingestEndpoint; pass --ingest", policyName)
			}
			if window <= 0 {
				window = 7 * 24 * time.Hour
			}

			records, err := costclient.New(endpoint).Fetch(ctx)
			if err != nil {
				return err
			}
			summary := costclient.Summarize(records)

			var deployments appsv1.DeploymentList
			if err := c.List(ctx, &deployments); err != nil {
				return err
			}

			weights := report.NamespaceWeights(deployments.Items, window)
			totalCores := report.TotalRequestedCores(deployments.Items)
			monthly := summary.MonthlyTotal()
			allocation := attribution.Allocate(monthly, weights)

			names := make([]string, 0, len(allocation))
			for ns := range allocation {
				names = append(names, ns)
			}
			sort.Strings(names)

			days := summary.Days
			if days < 1 {
				days = 1
			}

			fmt.Printf("total: %s (%d-day export, %d records)\n",
				report.FormatMoney(monthly, summary.Currency), days, summary.Records)
			fmt.Printf("requested cores: %.2f\n\n", totalCores)

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAMESPACE\tREQUEST-HOURS\tMONTHLY COST")
			for _, ns := range names {
				fmt.Fprintf(w, "%s\t%.1f\t%s\n", ns, weights[ns], report.FormatMoney(allocation[ns], summary.Currency))
			}
			return w.Flush()
		},
	}

	cmd.Flags().StringVar(&ingestURL, "ingest", "", "ingest base URL (defaults to CostPolicy.spec.ingestEndpoint)")
	cmd.Flags().StringVar(&policyName, "policy", "default", "CostPolicy to read the ingest endpoint from")
	cmd.Flags().DurationVar(&window, "window", 0, "request window (defaults to the CostPolicy lookback or 7d)")
	return cmd
}
