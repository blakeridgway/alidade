# Cost attribution

Azure Cost Management exports invoice cost per **Azure resource** (VM scale
set, disk, load balancer, egress), not per Kubernetes namespace. Alidade does
not pretend otherwise. v0 uses proportional allocation and labels the result as
an estimate everywhere it is surfaced.

## Pipeline

1. **Ingest.** `alidade-ingest` reads the export from Blob Storage (CSV or
   gzipped CSV; Parquet is a v0.1 addition).
2. **Filter.** Keep resources in the AKS node resource group (`MC_*`) plus
   associated disks and load balancers.
3. **Aggregate.** Sum to a cluster-level daily cost in the billing currency.
4. **Allocate.** Split that cost across namespaces proportional to
   request-hours (default) or usage-hours.

## Formula

For namespace `n` with weight `w_n`:

```
share_n = total_cost * (w_n / sum(w))
overhead = total_cost - sum(share_n)
```

`overhead` is exposed under the synthetic namespace `cluster-overhead`. It
absorbes the control plane, system components, and decimal rounding, so the
allocated shares always sum exactly to the invoice total.

## Surfacing

- `alidade cost` prints the per-namespace split plus the `cluster-overhead`
  remainder for the current cluster.
- When `CostPolicy.spec.ingestEndpoint` is set, the operator derives
  `cost-per-core-month = monthly cluster cost / total requested cores` and
  fills `RightsizingRecommendation.spec.estimatedMonthlySavings` from the
  current-versus-recommended CPU delta, multiplied by the replica count.
- The ingest normalizes `MM/DD/YYYY`, `YYYYMMDD`, and ISO 8601 dates to
  `YYYY-MM-DD` and assumes daily export rows. `Summary.Days` is the span of `period`
  values, and the monthly total scales the export total by `30 / days`. A
  monthly-summary export needs a normalization pass before it is used this way.

## Caveats

- This is a **shared-cost model**. A namespace that requests a lot but uses
  little still pays for what it reserved. That is intentional: the goal is to
  make reservations visible.
- Storage and LoadBalancer costs are not yet mapped to the owning PVC or
  Service. v0.1 will join `PersistentVolume` volume handles and Service
  annotations to Azure resource IDs.
- Spot and reserved-instance discounts are reflected in the export, so the
  cluster total is correct even though the per-namespace split remains an
  estimate.
- The export must be configured for the subscription and resource group that
  contains the cluster.

## Why decimal strings

Floating point loses money at scale. Records carry cost and quantity as
decimal strings across the wire, and the Go side uses `shopspring/decimal`.
Never introduce a `float64` into the allocation path.
