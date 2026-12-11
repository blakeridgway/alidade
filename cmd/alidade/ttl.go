package main

import (
	"context"
	"errors"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/blakeridgway/alidade/internal/ttl"
)

type clientFactory func() (ctrlclient.Client, error)

func newTTLCmd() *cobra.Command {
	return newTTLCmdWithClient(newClient)
}

func newTTLCmdWithClient(factory clientFactory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ttl",
		Short: "Inspect and update namespace TTLs",
	}

	cmd.AddCommand(
		newTTLListCmd(factory),
		newTTLExtendCmd(factory),
		newTTLSetCmd(factory),
	)
	return cmd
}

func newTTLListCmd(factory clientFactory) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List namespaces with an expiry",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := factory()
			if err != nil {
				return err
			}

			var list corev1.NamespaceList
			if err := c.List(cmd.Context(), &list); err != nil {
				return err
			}

			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAMESPACE\tEXPIRES-AT\tOWNER")
			for _, ns := range list.Items {
				expires := ns.Annotations[ttl.ExpiresAtAnnotation]
				if expires == "" {
					continue
				}
				fmt.Fprintf(w, "%s\t%s\t%s\n", ns.Name, expires, ns.Annotations[ttl.OwnerAnnotation])
			}
			return w.Flush()
		},
	}
}

func newTTLExtendCmd(factory clientFactory) *cobra.Command {
	return &cobra.Command{
		Use:     "extend <namespace> <duration>",
		Short:   "Extend a namespace expiry",
		Long:    "Extend adds a positive Go duration (for example 24h or 90m) to an existing expires-at annotation.",
		Example: "  alidade ttl extend preview-4312 24h",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			duration, err := ttl.ParseDuration(args[1])
			if err != nil {
				return err
			}

			c, err := factory()
			if err != nil {
				return err
			}
			ctx := cmd.Context()

			var ns corev1.Namespace
			if err := c.Get(ctx, ctrlclient.ObjectKey{Name: args[0]}, &ns); err != nil {
				return fmt.Errorf("get namespace %q: %w", args[0], err)
			}

			current, err := ttl.Expiry(&ns)
			if err != nil {
				if errors.Is(err, ttl.ErrNoExpiry) {
					return fmt.Errorf("namespace %q has no %s annotation; use `alidade ttl set` first",
						ns.Name, ttl.ExpiresAtAnnotation)
				}
				return fmt.Errorf("read expiry for namespace %q: %w", ns.Name, err)
			}

			expiry := current.Add(duration)
			if err := updateExpiry(ctx, c, &ns, expiry); err != nil {
				return fmt.Errorf("update namespace %q: %w", ns.Name, err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "namespace/%s expires at %s\n",
				ns.Name, expiry.UTC().Format(time.RFC3339))
			return nil
		},
	}
}

func newTTLSetCmd(factory clientFactory) *cobra.Command {
	return &cobra.Command{
		Use:   "set <namespace> <expiry>",
		Short: "Set a namespace expiry",
		Long:  "Set replaces the expires-at annotation with an absolute RFC3339 timestamp or YYYY-MM-DD date (midnight UTC).",
		Example: "  alidade ttl set preview-4312 2026-12-11T09:00:00Z\n" +
			"  alidade ttl set preview-4312 2026-12-11",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			expiry, err := ttl.ParseExpiry(args[1])
			if err != nil {
				return err
			}

			c, err := factory()
			if err != nil {
				return err
			}
			ctx := cmd.Context()

			var ns corev1.Namespace
			if err := c.Get(ctx, ctrlclient.ObjectKey{Name: args[0]}, &ns); err != nil {
				return fmt.Errorf("get namespace %q: %w", args[0], err)
			}

			if err := updateExpiry(ctx, c, &ns, expiry); err != nil {
				return fmt.Errorf("update namespace %q: %w", ns.Name, err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "namespace/%s expires at %s\n",
				ns.Name, expiry.UTC().Format(time.RFC3339))
			return nil
		},
	}
}

func updateExpiry(ctx context.Context, c ctrlclient.Client, ns *corev1.Namespace, expiry time.Time) error {
	patch := ctrlclient.MergeFrom(ns.DeepCopy())
	if ns.Annotations == nil {
		ns.Annotations = map[string]string{}
	}
	ns.Annotations[ttl.ExpiresAtAnnotation] = expiry.UTC().Format(time.RFC3339)
	return c.Patch(ctx, ns, patch)
}
