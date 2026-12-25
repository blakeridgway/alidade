mod azure;
mod normalize;
mod store;

use axum::{extract::State, routing::get, Json, Router};
use store::Store;
use tokio::signal::unix::{signal, SignalKind};
use tracing_subscriber::EnvFilter;

#[tokio::main]
async fn main() -> anyhow::Result<()> {
    tracing_subscriber::fmt()
        .with_env_filter(
            EnvFilter::try_from_default_env().unwrap_or_else(|_| EnvFilter::new("info")),
        )
        .init();

    let records = match std::env::var("ALIDADE_EXPORT") {
        Ok(path) => {
            let path = std::path::PathBuf::from(path);
            let rows = azure::load_export(&path)?;
            tracing::info!(path = %path.display(), rows = rows.len(), "loaded cost export");
            rows
        }
        Err(_) => {
            tracing::warn!("ALIDADE_EXPORT not set; starting with no cost data");
            Vec::new()
        }
    };

    let aks_rows = records.iter().filter(|row| row.is_aks_related()).count();
    tracing::info!(rows = records.len(), aks_rows, "cost records ready");

    let state = Store::new(records);
    if state.is_empty() {
        tracing::warn!("cost store is empty; reports will show no spend");
    }

    let app = Router::new()
        .route("/healthz", get(|| async { "ok" }))
        .route("/costs", get(costs))
        .route("/metrics", get(metrics))
        .with_state(state);

    let addr = std::env::var("ALIDADE_BIND").unwrap_or_else(|_| "0.0.0.0:8090".to_string());
    let listener = tokio::net::TcpListener::bind(&addr).await?;
    tracing::info!(addr = %addr, "alidade-ingest listening");
    axum::serve(listener, app)
        .with_graceful_shutdown(shutdown_signal()?)
        .await?;
    tracing::info!("alidade-ingest stopped");
    Ok(())
}

/// Resolves on SIGTERM or SIGINT. The service is PID 1 in its container, where
/// signals without a handler are ignored and every rollout would wait for the
/// kubelet to send SIGKILL.
fn shutdown_signal() -> std::io::Result<impl std::future::Future<Output = ()>> {
    let mut terminate = signal(SignalKind::terminate())?;
    let mut interrupt = signal(SignalKind::interrupt())?;
    Ok(async move {
        tokio::select! {
            _ = terminate.recv() => {}
            _ = interrupt.recv() => {}
        }
    })
}

async fn costs(State(store): State<Store>) -> Json<Vec<normalize::CostRecord>> {
    Json(store.records().to_vec())
}

async fn metrics(State(store): State<Store>) -> String {
    format!(
        "# HELP alidade_ingest_records_total Number of cost records loaded.\n\
        # TYPE alidade_ingest_records_total gauge\n\
        alidade_ingest_records_total {}\n",
        store.len()
    )
}
