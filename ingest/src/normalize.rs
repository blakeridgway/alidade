use serde::Serialize;

/// CostRecord is a normalized row from an Azure Cost Management export.
#[derive(Debug, Clone, Serialize)]
pub struct CostRecord {
    pub period: String,
    pub subscription_id: String,
    pub resource_group: String,
    pub resource_id: String,
    pub meter: String,
    pub quantity: String,
    pub cost: String,
    pub currency: String,
}

impl CostRecord {
    /// Heuristic: AKS node resource groups are prefixed with `MC_`.
    pub fn is_aks_related(&self) -> bool {
        let rg = self.resource_group.to_ascii_lowercase();
        let id = self.resource_id.to_ascii_lowercase();
        rg.starts_with("mc_") || id.contains("microsoft.containerservice/managedclusters")
    }
}

/// Convert an export date to the `YYYY-MM-DD` the cost contract requires.
///
/// Azure writes `MM/DD/YYYY`, `YYYYMMDD`, or ISO 8601 depending on the export.
/// Unrecognized values are passed through so the problem stays visible.
pub fn normalize_period(raw: &str) -> String {
    let raw = raw.trim();
    let date = raw.split(['T', ' ']).next().unwrap_or_default();

    let parts = if date.contains('/') {
        match date.split('/').collect::<Vec<_>>()[..] {
            [month, day, year] => Some((year, month, day)),
            _ => None,
        }
    } else if date.contains('-') {
        match date.split('-').collect::<Vec<_>>()[..] {
            [year, month, day] => Some((year, month, day)),
            _ => None,
        }
    } else if date.len() == 8 && date.is_ascii() {
        Some((&date[..4], &date[4..6], &date[6..]))
    } else {
        None
    };

    parts
        .and_then(|(year, month, day)| {
            let year = year.parse::<u16>().ok().filter(|y| *y >= 1000)?;
            let month = month.parse::<u8>().ok().filter(|m| (1..=12).contains(m))?;
            let day = day.parse::<u8>().ok().filter(|d| (1..=31).contains(d))?;
            Some(format!("{year:04}-{month:02}-{day:02}"))
        })
        .unwrap_or_else(|| raw.to_string())
}

#[cfg(test)]
mod tests {
    use super::normalize_period;

    #[test]
    fn normalizes_azure_date_formats() {
        for (raw, want) in [
            ("2026-12-01", "2026-12-01"),
            ("2026-12-01T00:00:00Z", "2026-12-01"),
            ("20261201", "2026-12-01"),
            ("12/01/2026", "2026-12-01"),
            ("1/2/2026", "2026-01-02"),
            (" 12/31/2026 00:00:00 ", "2026-12-31"),
        ] {
            assert_eq!(normalize_period(raw), want, "input {raw:?}");
        }
    }

    #[test]
    fn passes_unrecognized_dates_through() {
        for raw in ["", "31/12/2026", "December 2026", "2026-13-01", "12/2026"] {
            assert_eq!(normalize_period(raw), raw);
        }
    }
}
