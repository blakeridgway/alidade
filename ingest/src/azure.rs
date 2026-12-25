use std::fs::File;
use std::io::Read;
use std::path::Path;

use anyhow::{Context, Result};

use crate::normalize::{normalize_period, CostRecord};

/// Load a CSV or gzipped CSV export into normalized records.
pub fn load_export(path: &Path) -> Result<Vec<CostRecord>> {
    let file = File::open(path).with_context(|| format!("open {}", path.display()))?;

    let reader: Box<dyn Read> = if path.extension().and_then(|e| e.to_str()) == Some("gz") {
        Box::new(flate2::read::GzDecoder::new(file))
    } else {
        Box::new(file)
    };

    let mut rdr = csv::ReaderBuilder::new().flexible(true).from_reader(reader);
    let headers = rdr.headers().context("read CSV headers")?.clone();
    let index = Index::new(&headers);

    let mut out = Vec::new();
    for row in rdr.records() {
        let row = row.context("read CSV row")?;
        out.push(CostRecord {
            period: normalize_period(
                &index.get(&row, &["UsageDate", "Date", "BillingPeriodStartDate"]),
            ),
            subscription_id: index.get(&row, &["SubscriptionId", "SubscriptionGuid"]),
            resource_group: index.get(&row, &["ResourceGroup", "ResourceGroupName"]),
            resource_id: index.get(&row, &["ResourceId", "InstanceId"]),
            meter: index.get(&row, &["MeterName", "Meter", "MeterCategory"]),
            quantity: index.get(&row, &["Quantity", "UsageQuantity"]),
            cost: index.get(&row, &["CostInBillingCurrency", "Cost", "PreTaxCost"]),
            currency: index.get(&row, &["BillingCurrency", "Currency"]),
        });
    }
    Ok(out)
}

struct Index {
    headers: Vec<String>,
}

impl Index {
    fn new(headers: &csv::StringRecord) -> Self {
        Self {
            headers: headers
                .iter()
                .map(|h| h.trim().to_ascii_lowercase())
                .collect(),
        }
    }

    fn get(&self, row: &csv::StringRecord, names: &[&str]) -> String {
        for name in names {
            let needle = name.to_ascii_lowercase();
            if let Some(i) = self.headers.iter().position(|h| h == &needle) {
                if let Some(value) = row.get(i) {
                    return value.trim().to_string();
                }
            }
        }
        String::new()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn loads_sample_export() {
        let rows = load_export(std::path::Path::new("../testdata/azure_export/sample.csv"))
            .expect("load sample export");
        assert_eq!(rows.len(), 3);
        assert_eq!(rows[0].resource_group, "MC_rg-prod_aks-prod_westus2");
        assert!(rows[0].is_aks_related());
        assert_eq!(rows[0].cost, "892.50");
    }

    #[test]
    fn loads_gzipped_export_and_filters_aks() {
        let rows = load_export(std::path::Path::new(
            "../testdata/azure_export/gzip_export.csv.gz",
        ))
        .expect("load gzipped export");

        assert_eq!(rows.len(), 4);

        let first = &rows[0];
        assert_eq!(first.period, "2026-12-01");
        assert_eq!(
            first.subscription_id,
            "00000000-0000-0000-0000-000000000001"
        );
        assert_eq!(first.resource_group, "MC_rg-prod_aks-prod_westus2");
        assert!(first
            .resource_id
            .contains("/virtualMachineScaleSets/aks-nodepool1-12345678-vmss"));
        assert_eq!(first.meter, "Standard_D4s_v5");
        assert_eq!(first.quantity, "744");
        assert_eq!(first.cost, "892.50");
        assert_eq!(first.currency, "USD");

        let aks_rows: Vec<_> = rows.iter().filter(|row| row.is_aks_related()).collect();
        assert_eq!(aks_rows.len(), 3);

        let non_aks = rows
            .iter()
            .find(|row| row.resource_group == "rg-shared")
            .expect("non-AKS fixture row");
        assert_eq!(non_aks.cost, "5.00");
        assert!(!non_aks.is_aks_related());
    }
}
