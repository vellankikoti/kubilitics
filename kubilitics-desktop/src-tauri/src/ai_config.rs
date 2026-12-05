// AI Settings — keychain round-trip + brain hot-wire.
//
// Commands:
//   save_ai_config       — persists YAML (non-secret) + keychain (key), then
//                          hot-wires the brain via POST /api/v1/config/provider.
//   load_ai_config       — reads YAML + cached has_api_key flag. Never probes
//                          keychain on load (avoids macOS ACL dialog on rebuilds).
//   test_llm_connection  — direct ping to the configured LLM provider.
//   list_ollama_models   — fetches model list from an Ollama server.
//   detect_available_providers — scans env + localhost for usable providers.
//   get_budget_status / reset_budget — thin wrappers to brain /admin/budget/*.
//
// Security: the raw API key is NEVER returned to the webview.

use serde::{Deserialize, Serialize};
use std::fs;
use std::path::PathBuf;
use tauri::{command, AppHandle};

const KEYCHAIN_SERVICE: &str = "kubilitics";
const ENV_API_KEY: &str = "KUBILITICS_LLM_API_KEY";

/// Provider-specific environment variables. SINGLE SOURCE OF TRUTH —
/// both `detect_available_providers` (offers Quick Connect for these
/// providers when their env var is set) AND `test_llm_connection` (falls
/// back to these env vars when neither cfg.api_key nor the keychain has
/// a key) consume this table. Keep them in sync by editing this one
/// place.
///
/// Format: (env_var, provider, model, base_url)
///   - env_var: the env var to check
///   - provider: "openai" | "anthropic" | "custom"
///   - model:    the recommended model for this provider/key combo
///   - base_url: for "custom" providers, the URL that disambiguates
///               Together vs Groq vs others. Empty for openai/anthropic.
///
/// Spec: docs/superpowers/specs/2026-04-26-ai-status-single-source-design.md
pub const PROVIDER_ENV_SOURCES: &[(&str, &str, &str, &str)] = &[
    ("OPENAI_API_KEY",    "openai",    "gpt-4o-mini",                    ""),
    ("ANTHROPIC_API_KEY", "anthropic", "claude-3-5-sonnet-latest",       ""),
    ("TOGETHER_API_KEY",  "custom",    "Qwen/Qwen2.5-7B-Instruct-Turbo", "https://api.together.xyz/v1"),
    ("GROQ_API_KEY",      "custom",    "llama-3.3-70b-versatile",        "https://api.groq.com/openai/v1"),
];

/// Look up an API key from the provider-specific env-var table that
/// matches `cfg.provider` (and, for "custom" providers, `cfg.base_url`).
/// Returns None when no entry matches, when the matching env var is
/// unset, or when its value is empty.
///
/// This is the bridge that keeps `detect_available_providers` and
/// `test_llm_connection` in agreement: if a provider was advertised as
/// available because its env var is set, the test path can find that
/// same key without going through the keychain.
pub fn provider_env_key(provider: &str, base_url: &str) -> Option<String> {
    for (var, p, _model, b) in PROVIDER_ENV_SOURCES {
        if *p != provider {
            continue;
        }
        // For openai/anthropic, base_url is empty in the table — accept
        // any cfg.base_url (the user may set a custom proxy). For
        // "custom" the table's base_url disambiguates between Together /
        // Groq / future entries; require an exact match.
        if !b.is_empty() && *b != base_url {
            continue;
        }
        if let Ok(v) = std::env::var(var) {
            if !v.is_empty() {
                return Some(v);
            }
        }
    }
    None
}

#[derive(Debug, Serialize, Deserialize, Clone)]
pub struct AIConfig {
    pub provider: String, // openai | anthropic | ollama | custom
    pub model: String,
    #[serde(default)]
    pub base_url: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub api_key: Option<String>,
    #[serde(default)]
    pub has_api_key: bool,
}

fn app_config_dir() -> Result<PathBuf, String> {
    let base = dirs::config_dir().ok_or_else(|| "no config dir".to_string())?;
    let dir = base.join("kubilitics");
    fs::create_dir_all(&dir).map_err(|e| format!("mkdir failed: {}", e))?;
    Ok(dir)
}

fn config_yaml_path() -> Result<PathBuf, String> {
    Ok(app_config_dir()?.join("config.yaml"))
}

// ── Keychain wrappers ────────────────────────────────────────────────────
//
// Phase 2 / Gap 6 — single cross-platform implementation via the `keyring`
// crate. The crate binds natively to:
//   - macOS: Keychain Services (same store the old `security` CLI used)
//   - Windows: Credential Manager (wincred)
//   - Linux: libsecret / Secret Service (gnome-keyring, kwallet)
//
// The previous implementation shelled out to `security` on macOS and
// plaintext-wrote to `.{provider}.key` on Linux/Windows — a spec
// violation (Section 3 line 100-102 mandates OS-native keychain on all
// three platforms). This rewrite closes that gap.

fn keychain_set(account: &str, secret: &str) -> Result<(), String> {
    crate::secure_store::set_secret(KEYCHAIN_SERVICE, account, secret)
}

fn keychain_get(account: &str) -> Result<Option<String>, String> {
    crate::secure_store::get_secret(KEYCHAIN_SERVICE, account)
}

#[cfg(test)]
fn keychain_delete(account: &str) -> Result<(), String> {
    crate::secure_store::delete_secret(KEYCHAIN_SERVICE, account)
}

// ── YAML persistence (non-secret fields) ─────────────────────────────────

#[derive(Debug, Serialize, Deserialize, Default)]
struct YamlPayload {
    provider: String,
    model: String,
    #[serde(default)]
    base_url: String,
    /// Cached "we saved a key previously" flag. DELIBERATELY not the
    /// ground truth — ground truth is whether the keychain Entry returns
    /// a value when the brain actually tries to use it. We avoid probing
    /// the keychain on every page load because macOS binds keychain ACLs
    /// to a binary signature hash: every `cargo tauri dev` rebuild
    /// changes the hash, the ACL no longer matches, and the OS pops the
    /// "enter login password" dialog on every hydrate(). That dialog is
    /// what users see as "dangerously annoying UX". Instead, we flip
    /// this flag to true on save_ai_config() (we just wrote a key) and
    /// to false when the user explicitly clears. The UI uses this to
    /// render "configured" vs "needs API key". Staleness is bounded:
    /// test_llm_connection() and real brain calls always hit the
    /// keychain and surface authoritative errors.
    #[serde(default)]
    has_api_key: bool,
    /// One-shot migration flag: set to true the first time we've
    /// authoritatively probed the keychain to populate `has_api_key`.
    /// Before this, `has_api_key` might be a false-negative for users
    /// upgrading from a pre-cached-flag build (they saved a key, the
    /// old code probed on every load, the new code reads the yaml —
    /// and the yaml defaulted to `false` because the field didn't
    /// exist yet). The UI calls `migrate_has_api_key` on first mount
    /// when this is false; that command probes the keychain once
    /// (one expected password prompt, with a clear preface toast),
    /// writes the correct flag, and sets this to true. No further
    /// keychain access on page load thereafter.
    #[serde(default)]
    migrated_keychain_probe: bool,
}

fn write_yaml(cfg: &AIConfig, has_api_key: bool, migrated_keychain_probe: bool) -> Result<(), String> {
    let payload = YamlPayload {
        provider: cfg.provider.clone(),
        model: cfg.model.clone(),
        base_url: cfg.base_url.clone(),
        has_api_key,
        migrated_keychain_probe,
    };
    let yaml = serde_yaml::to_string(&payload).map_err(|e| format!("yaml: {}", e))?;
    fs::write(config_yaml_path()?, yaml).map_err(|e| format!("write: {}", e))
}

fn read_yaml() -> Result<Option<YamlPayload>, String> {
    let path = config_yaml_path()?;
    if !path.exists() {
        return Ok(None);
    }
    let s = fs::read_to_string(&path).map_err(|e| format!("read: {}", e))?;
    let p: YamlPayload = serde_yaml::from_str(&s).map_err(|e| format!("parse: {}", e))?;
    Ok(Some(p))
}

// ── Commands ─────────────────────────────────────────────────────────────

// The webview is untrusted: the Rust command is the authority for what a
// valid AIConfig looks like. Centralized here so save_ai_config has a
// single validate-then-commit shape. Errors surface back as toast.
const VALID_PROVIDERS: &[&str] = &["openai", "anthropic", "ollama", "custom"];
const MAX_MODEL_LEN: usize = 100;

fn validate_ai_config(cfg: &AIConfig) -> Result<(), String> {
    if !VALID_PROVIDERS.contains(&cfg.provider.as_str()) {
        return Err(format!(
            "invalid provider {:?}: must be one of {:?}",
            cfg.provider, VALID_PROVIDERS
        ));
    }
    if cfg.model.trim().is_empty() {
        return Err("model must not be empty".to_string());
    }
    if cfg.model.len() > MAX_MODEL_LEN {
        return Err(format!(
            "model name too long: {} chars, max {}",
            cfg.model.len(),
            MAX_MODEL_LEN
        ));
    }
    if !cfg.base_url.trim().is_empty() {
        url::Url::parse(&cfg.base_url).map_err(|e| format!("invalid base_url: {}", e))?;
    }
    Ok(())
}

/// Result of save_ai_config — the UI needs more than "ok / err" to render
/// an honest post-save state. Previously this returned `()` and silently
/// dropped brain-hot-wire failures, which is why users saw "Connected
/// 81ms" on the Test line while the top-bar pill stayed "AI Unreachable":
/// the local test talks directly to the LLM, but the brain (which owns
/// the /ai/capabilities endpoint driving the pill) never got the new
/// config. Now we surface both signals.
#[derive(Debug, Serialize, Deserialize, Default)]
pub struct SaveResult {
    /// Yaml + keychain persisted. Always true if the command returned Ok.
    pub saved: bool,
    /// True iff the POST to the brain's /api/v1/config/provider endpoint
    /// succeeded. When false, the brain is unaware of the new config —
    /// chat would 404 or use stale config. UI should surface a warning.
    pub brain_hotwire_ok: bool,
    /// Human-readable explanation when brain_hotwire_ok=false. Empty
    /// string when everything worked.
    pub brain_hotwire_error: String,
}

/// Inner implementation — accepts an explicit brain URL so tests can call it
/// without needing a real AppHandle (they pass an empty string to skip hotwire).
#[allow(dead_code)]
pub(crate) async fn save_ai_config_inner(cfg: &AIConfig, brain_url: &str) -> Result<SaveResult, String> {
    save_ai_config_impl(cfg, brain_url).await
}

#[command]
pub async fn save_ai_config(cfg: AIConfig, app_handle: AppHandle) -> Result<SaveResult, String> {
    let brain_url = crate::sidecar::brain_url_from_state(&app_handle);
    save_ai_config_impl(&cfg, &brain_url).await
}

async fn save_ai_config_impl(cfg: &AIConfig, brain_url: &str) -> Result<SaveResult, String> {
    validate_ai_config(&cfg)?;

    // Pull the key: either the user just pasted one (cfg.api_key) or we
    // already have one in the keychain from a previous save. Track
    // whether a key ended up present so we can persist the cached flag
    // alongside the non-secret fields.
    let (live_key, has_api_key) = match cfg.api_key.as_deref().map(str::trim) {
        Some(k) if !k.is_empty() => {
            keychain_set(&cfg.provider, k)?;
            (k.to_string(), true)
        }
        _ => {
            // No new key pasted. Check whether one already exists in the
            // keychain for this provider (reuse prior save). If the read
            // fails (e.g. dev-rebuild ACL mismatch), keep whatever the
            // yaml flag said before — reading the yaml is cheap and doesn't
            // prompt. Net effect: "key is still there, we just can't read
            // it right now" is preserved, so the UI doesn't flip to
            // needs-API-key after every rebuild.
            let existing = keychain_get(&cfg.provider).ok().flatten().unwrap_or_default();
            let flag = if !existing.is_empty() {
                true
            } else {
                read_yaml().ok().flatten().map(|y| y.has_api_key).unwrap_or(false)
            };
            (existing, flag)
        }
    };

    // For Ollama we don't need a key at all — the "configured" state is
    // entirely determined by provider + base_url + model. Reflect that in
    // the cached has_api_key flag so the UI badge stops saying
    // "needs API key" after a successful Ollama save.
    let effective_has_api_key = has_api_key || cfg.provider == "ollama";

    // Saving is itself an authoritative keychain touch — mark migration
    // complete so the UI doesn't re-probe on next launch.
    write_yaml(&cfg, effective_has_api_key, true)?;

    // Hot-wire the brain with the new provider/key via its
    // POST /api/v1/config/provider endpoint. Unlike a full restart, this
    // avoids port churn and the user never sees the AI drop to
    // "unreachable" in the middle of a save.
    //
    // We report success/failure honestly in the returned SaveResult —
    // previously this was logged to stderr and swallowed, producing the
    // "Test says Connected but the top-bar pill says AI Unreachable"
    // paradox. Now the UI can toast a clear "Saved but AI engine
    // didn't acknowledge the new config" warning instead of lying.
    let mut hotwire_ok = false;
    let mut hotwire_error = String::new();

    if !live_key.is_empty() || cfg.provider == "ollama" {
        let base = brain_url;
        let body = serde_json::json!({
            "provider": cfg.provider,
            "api_key": live_key,
            "model":   cfg.model,
            "base_url": cfg.base_url,
        });
        let client = reqwest::Client::builder()
            .timeout(std::time::Duration::from_secs(8))
            .build()
            .map_err(|e| format!("http client: {}", e))?;
        match client
            .post(format!("{}/api/v1/config/provider", base.trim_end_matches('/')))
            .json(&body)
            .send()
            .await
        {
            Ok(resp) => {
                let status = resp.status();
                if status.is_success() {
                    hotwire_ok = true;
                } else {
                    // Brain is reachable but rejected the config —
                    // usually means the adapter init failed (wrong URL,
                    // model not pulled, bad key). Surface the response
                    // body so the UI shows the real reason.
                    let body = resp.text().await.unwrap_or_default();
                    hotwire_error = format!(
                        "AI engine rejected the config (HTTP {}): {}",
                        status.as_u16(),
                        redact(&body).chars().take(400).collect::<String>()
                    );
                    eprintln!("save_ai_config: brain hot-wire {}", hotwire_error);
                }
            }
            Err(e) => {
                hotwire_error = format!(
                    "AI engine is unreachable ({}). The config is saved \
                     and will apply the next time the engine starts.",
                    redact(&format!("{}", e))
                );
                eprintln!("save_ai_config: brain hot-wire {}", hotwire_error);
            }
        }
    } else {
        // Provider is openai/anthropic/custom, no key was provided and
        // none was in the keychain. Nothing to hot-wire; the brain will
        // pick up the new yaml on next restart (or when the user provides
        // a key). Treat as non-failure — the save itself succeeded.
        hotwire_ok = true;
    }

    Ok(SaveResult {
        saved: true,
        brain_hotwire_ok: hotwire_ok,
        brain_hotwire_error: hotwire_error,
    })
}

#[command]
pub async fn load_ai_config() -> Result<AIConfig, String> {
    // Read non-secret fields + cached has_api_key flag from YAML.
    // IMPORTANT: DO NOT probe the keychain here. Reading the keychain
    // triggers the macOS "enter login password to allow access" dialog
    // every time the binary signature hash doesn't match the stored ACL
    // — which is every `cargo tauri dev` rebuild. Previously load_ai_config
    // was called on every AI Settings page mount, so opening the page
    // after any dev rebuild produced a password prompt. Authoritative
    // keychain access happens only on explicit user actions:
    //   save_ai_config         (writing a new key)
    //   test_llm_connection   (testing the current key)
    //   brain spawn via POST /api/v1/config/provider in save_ai_config
    // All three are user-initiated, so the dialog they might trigger is
    // expected and consented to.
    let yaml = read_yaml()?.unwrap_or(YamlPayload {
        provider: "openai".to_string(),
        model: "gpt-4o".to_string(),
        base_url: String::new(),
        has_api_key: false,
        migrated_keychain_probe: false,
    });
    // Env-var override: when an API key is injected via env (CI, headless
    // Helm installs, bench configs) report present regardless of the yaml
    // cache. Env-var access does not touch the keychain.
    let env_key_present = std::env::var(ENV_API_KEY)
        .ok()
        .filter(|v| !v.is_empty())
        .is_some();
    let key_present = env_key_present || yaml.has_api_key;
    Ok(AIConfig {
        provider: yaml.provider,
        model: yaml.model,
        base_url: yaml.base_url,
        api_key: None, // NEVER return the raw key to the webview
        has_api_key: key_present,
    })
}

#[command]
pub async fn test_llm_connection(cfg: AIConfig) -> Result<TestResult, String> {
    // Resolve the key — trim whitespace defensively (clipboard paste often
    // includes a trailing newline). Lookup order (most specific first):
    //   1. cfg.api_key — the user just pasted one in the Settings input.
    //   2. KUBILITICS_LLM_API_KEY env — generic ops override.
    //   3. keychain_get(&cfg.provider) — previously saved.
    //   4. provider_env_key(provider, base_url) — provider-specific env
    //      var (OPENAI_API_KEY / TOGETHER_API_KEY / etc.). Same table that
    //      detect_available_providers uses, so Quick Connect and Manual
    //      Test agree about whether a key is present.
    let key: Option<String> = cfg
        .api_key
        .as_deref()
        .map(str::trim)
        .filter(|k| !k.is_empty())
        .map(str::to_string)
        .or_else(|| std::env::var(ENV_API_KEY).ok().filter(|v| !v.is_empty()))
        .or_else(|| keychain_get(&cfg.provider).ok().flatten().filter(|v| !v.is_empty()))
        .or_else(|| provider_env_key(&cfg.provider, &cfg.base_url))
        .map(|k| k.trim().to_string());

    match cfg.provider.as_str() {
        "openai" | "anthropic" | "custom" => {
            if key.as_deref().unwrap_or("").is_empty() {
                return Err("missing API key (not in keychain or env)".to_string());
            }
        }
        "ollama" => { /* local — no key needed */ }
        _ => return Err(format!("unknown provider: {}", cfg.provider)),
    }

    // Best-effort liveness ping. Any error body is scrubbed before
    // bubbling. We keep the HTTP logic intentionally shallow — the
    // authoritative connection test lives in the brain; this desktop-side
    // probe is just to give users an instant pass/fail.
    //
    // Per-provider endpoints:
    //   openai/anthropic/custom  → POST /chat/completions (OpenAI-compat)
    //   ollama                   → GET /api/tags (Ollama-native)
    //
    // Ollama is a DIFFERENT API surface from OpenAI — it does not speak
    // /chat/completions at the root of the URL the user types in. (It
    // *can* speak OpenAI-compat at /v1/chat/completions, but we'd then
    // have to guess whether to append /v1 or not based on what the user
    // pasted. Fragile.) Instead we hit /api/tags: Ollama's list-models
    // endpoint — fast, returns 200 + JSON on a live server, no tokens
    // billed, no model needs to be loaded. This exactly matches the
    // brain's own Ollama adapter (brain/internal/llm/provider/ollama
    // also uses /api/tags for liveness), so if the test passes the real
    // path will too. If the user configured a model that isn't pulled
    // on the remote server, we additionally flag that as a warning so
    // Test doesn't lie with a green tick when the actual chat will 404.
    let base = if cfg.base_url.is_empty() {
        default_base_url(&cfg.provider)
    } else {
        cfg.base_url.clone()
    };
    let model = if cfg.model.is_empty() {
        default_model(&cfg.provider)
    } else {
        cfg.model.clone()
    };

    let client = reqwest::Client::builder()
        .timeout(std::time::Duration::from_secs(15))
        .build()
        .map_err(|e| format!("http client: {}", e))?;
    let start = std::time::Instant::now();

    if cfg.provider == "ollama" {
        let base_normalized = normalize_ollama_url(&base);
        let url = format!("{}/api/tags", base_normalized);
        let resp = client
            .get(&url)
            .send()
            .await
            .map_err(|e| redact(&format!("{}", e)))?;
        let status = resp.status().as_u16();
        if !resp.status().is_success() {
            let body = resp.text().await.unwrap_or_default();
            return Ok(TestResult {
                ok: false,
                status,
                latency_ms: start.elapsed().as_millis() as u64,
                error: Some(format!(
                    "Ollama /api/tags returned HTTP {}. Is {} actually an Ollama server? {}",
                    status,
                    base_normalized,
                    redact(&body).chars().take(200).collect::<String>()
                )),
            });
        }
        // Parse tags response and check the configured model exists. If
        // not, return ok=false with a friendly error — passing the
        // liveness test while the model is absent would make Save &
        // Test lie; the brain's first real chat would then 404.
        let body = resp.text().await.unwrap_or_default();
        let latency_ms = start.elapsed().as_millis() as u64;
        #[derive(Deserialize)]
        struct TagsResp {
            models: Vec<TagModel>,
        }
        #[derive(Deserialize)]
        struct TagModel {
            name: String,
        }
        let available: Vec<String> = serde_json::from_str::<TagsResp>(&body)
            .map(|t| t.models.into_iter().map(|m| m.name).collect())
            .unwrap_or_default();
        let model_present = model.is_empty() || available.iter().any(|m| m == &model);
        if !model_present {
            let sample: Vec<String> = available.iter().take(5).cloned().collect();
            return Ok(TestResult {
                ok: false,
                status,
                latency_ms,
                error: Some(format!(
                    "Ollama server is reachable ({}ms) but model \"{}\" is not pulled there. Available models: {}{}",
                    latency_ms,
                    model,
                    if sample.is_empty() { "(none)".to_string() } else { sample.join(", ") },
                    if available.len() > sample.len() { format!(" (+{} more)", available.len() - sample.len()) } else { String::new() },
                )),
            });
        }
        return Ok(TestResult {
            ok: true,
            status,
            latency_ms,
            error: None,
        });
    }

    // OpenAI-compat path (openai, anthropic, custom).
    let resp = client
        .post(format!("{}/chat/completions", base.trim_end_matches('/')))
        .bearer_auth(key.as_deref().unwrap_or(""))
        .json(&serde_json::json!({
            "model": model,
            "messages": [{"role":"user","content":"ping"}],
            "max_tokens": 10,
        }))
        .send()
        .await
        .map_err(|e| redact(&format!("{}", e)))?;
    let ok = resp.status().is_success();
    let status = resp.status().as_u16();
    let body = resp.text().await.unwrap_or_default();
    Ok(TestResult {
        ok,
        status,
        latency_ms: start.elapsed().as_millis() as u64,
        error: if ok { None } else { Some(redact(&body)) },
    })
}

#[derive(Debug, Serialize, Deserialize)]
pub struct TestResult {
    pub ok: bool,
    pub status: u16,
    pub latency_ms: u64,
    pub error: Option<String>,
}

/// list_ollama_models — hits `<base_url>/api/tags` on a user-specified
/// Ollama server and returns the list of model names actually pulled
/// there. Used by the AI Settings UI to populate the Model dropdown
/// dynamically for Ollama (local or remote) — hardcoded defaults like
/// "llama3" produce Test failures for users whose servers have
/// different models pulled (e.g. iximiuz Playground Ollama has
/// qwen2.5:3b, not llama3).
///
/// Normalizes the base URL the same way test_llm_connection does:
/// strip trailing slash, strip trailing /v1 (OpenAI-compat path), so
/// users pasting either variant get the same behavior.
///
/// Empty `base_url` falls back to http://localhost:11434 so the
/// default-provider-picked-from-dropdown path works without the user
/// typing anything.
#[command]
pub async fn list_ollama_models(base_url: String) -> Result<Vec<String>, String> {
    let base = if base_url.trim().is_empty() {
        "http://localhost:11434".to_string()
    } else {
        normalize_ollama_url(base_url.trim())
    };
    let url = format!("{}/api/tags", base);
    let client = reqwest::Client::builder()
        .timeout(std::time::Duration::from_secs(10))
        .build()
        .map_err(|e| format!("http client: {}", e))?;
    let resp = client
        .get(&url)
        .send()
        .await
        .map_err(|e| format!("request failed: {}", e))?;
    if !resp.status().is_success() {
        return Err(format!(
            "Ollama /api/tags returned HTTP {} at {}",
            resp.status().as_u16(),
            base
        ));
    }
    #[derive(Deserialize)]
    struct TagsResp {
        models: Vec<TagModel>,
    }
    #[derive(Deserialize)]
    struct TagModel {
        name: String,
    }
    let body = resp.text().await.unwrap_or_default();
    let parsed: TagsResp = serde_json::from_str(&body)
        .map_err(|e| format!("could not parse Ollama tags response: {}", e))?;
    Ok(parsed.models.into_iter().map(|m| m.name).collect())
}

// ── Budget admin (Phase 2 / Gap 3) ───────────────────────────────────────
//
// The kubilitics-ai brain exposes /admin/budget/status + /admin/budget/reset
// on its loopback HTTP port. These desktop commands are thin wrappers so
// the AISettingsPage can surface spend + a Reset button without speaking
// HTTP directly from the webview.

#[derive(Debug, Serialize, Deserialize, Default)]
pub struct BudgetStatus {
    pub spent_usd: f64,
    pub cap_usd: f64,
}


#[derive(Debug, Serialize, Clone)]
pub struct DetectedProvider {
    pub provider: String, // openai | anthropic | ollama
    pub source: String,   // env | localhost | keychain
    pub model: String,    // recommended model
    pub base_url: String, // empty for hosted providers
    pub env_var: String,  // which env var was found (blank for localhost)
}

/// detect_available_providers — scans the user's environment + localhost for
/// any AI provider we support, so the UI can offer a one-click "Use this".
///
/// Order:
///   1. OPENAI_API_KEY in env   → openai / gpt-4o-mini
///   2. ANTHROPIC_API_KEY       → anthropic / claude-3-5-sonnet-latest
///   3. TOGETHER_API_KEY        → custom base_url=https://api.together.xyz/v1 / Qwen/Qwen2.5-7B-Instruct-Turbo
///   4. GROQ_API_KEY            → custom base_url=https://api.groq.com/openai/v1 / llama-3.3-70b-versatile
///   5. Ollama on localhost:11434 → ollama / llama3
///   6. Already in keychain     → the saved provider
///
/// Returns all detected options so the UI can rank them with the first as the
/// recommended default.
#[command]
pub async fn detect_available_providers() -> Result<Vec<DetectedProvider>, String> {
    let mut out: Vec<DetectedProvider> = Vec::new();

    for (var, provider, model, base_url) in PROVIDER_ENV_SOURCES {
        if !std::env::var(var).unwrap_or_default().is_empty() {
            out.push(DetectedProvider {
                provider: (*provider).into(),
                source: "env".into(),
                model: (*model).into(),
                base_url: (*base_url).into(),
                env_var: (*var).into(),
            });
        }
    }

    // Probe Ollama on localhost (best-effort, 1s timeout).  Must use async
    // reqwest here — Tauri commands already run on tokio, and block_on
    // inside a tokio worker panics with "Cannot start a runtime from
    // within a runtime".
    let ollama_ok = match reqwest::Client::builder()
        .timeout(std::time::Duration::from_secs(1))
        .build()
    {
        Ok(c) => c
            .get("http://localhost:11434/api/tags")
            .send()
            .await
            .map(|r| r.status().is_success())
            .unwrap_or(false),
        Err(_) => false,
    };
    if ollama_ok {
        out.push(DetectedProvider {
            provider: "ollama".into(),
            source: "localhost".into(),
            model: "llama3".into(),
            base_url: "http://localhost:11434".into(),
            env_var: String::new(),
        });
    }

    // Surface the keychain-stored config even when the env is empty, so
    // users who already connected once see that as an option.
    //
    // IMPORTANT: DO NOT probe the keychain here. A raw keychain_get()
    // triggers the macOS "enter login password" dialog every time the
    // binary signature hash doesn't match the stored ACL — which is
    // every `cargo tauri dev` rebuild. Previously this function iterated
    // over all four providers and fired up to four keychain reads on
    // every AI Settings page mount, producing the password prompt users
    // reported as "dangerously annoying UX".
    //
    // Instead, consult the cached `has_api_key` flag in config.yaml
    // (written by save_ai_config) and surface only the currently-saved
    // provider. That's the one the user actually saved; we don't need
    // to fish for old entries across all providers.
    let saved = read_yaml().ok().flatten();
    if let Some(y) = saved {
        if y.has_api_key && !y.provider.is_empty() {
            let already_listed = out.iter().any(|p| p.provider == y.provider);
            if !already_listed {
                // Prefer the user's saved model/base_url over a default so
                // the "keychain" quick-connect reproduces the exact last
                // working config. Falls back to provider defaults if the
                // yaml somehow doesn't carry them.
                let default_model = match y.provider.as_str() {
                    "openai" => "gpt-4o-mini",
                    "anthropic" => "claude-3-5-sonnet-latest",
                    "ollama" => "llama3",
                    _ => "",
                };
                let default_base = if y.provider == "ollama" {
                    "http://localhost:11434".to_string()
                } else {
                    String::new()
                };
                out.push(DetectedProvider {
                    provider: y.provider.clone(),
                    source: "keychain".into(),
                    model: if y.model.is_empty() { default_model.to_string() } else { y.model.clone() },
                    base_url: if y.base_url.is_empty() { default_base } else { y.base_url.clone() },
                    env_var: String::new(),
                });
            }
        }
    }

    Ok(out)
}

#[command]
pub async fn get_budget_status(app_handle: AppHandle) -> Result<BudgetStatus, String> {
    let url = format!("{}/admin/budget/status", crate::sidecar::brain_url_from_state(&app_handle).trim_end_matches('/'));
    let resp = reqwest::Client::new()
        .get(&url)
        .send()
        .await
        .map_err(|e| redact(&format!("{}", e)))?;
    if !resp.status().is_success() {
        return Err(format!("HTTP {}", resp.status().as_u16()));
    }
    let body: BudgetStatus = resp.json().await.map_err(|e| format!("parse: {}", e))?;
    Ok(body)
}

#[command]
pub async fn reset_budget(app_handle: AppHandle) -> Result<(), String> {
    let url = format!("{}/admin/budget/reset", crate::sidecar::brain_url_from_state(&app_handle).trim_end_matches('/'));
    let resp = reqwest::Client::new()
        .post(&url)
        .send()
        .await
        .map_err(|e| redact(&format!("{}", e)))?;
    if !resp.status().is_success() {
        return Err(format!("HTTP {}", resp.status().as_u16()));
    }
    Ok(())
}

/// Strip trailing slash and optional `/v1` suffix so both native Ollama URLs
/// (`http://host:11434`) and OpenAI-compat URLs (`http://host:11434/v1`) are
/// normalised to the same root before appending `/api/tags` or `/api/chat`.
fn normalize_ollama_url(url: &str) -> String {
    url.trim_end_matches('/')
        .trim_end_matches("/v1")
        .to_string()
}

fn default_base_url(provider: &str) -> String {
    match provider {
        "anthropic" => "https://api.anthropic.com/v1".to_string(),
        // Ollama uses its NATIVE API surface at the root (/api/tags,
        // /api/chat, /api/generate). No /v1 suffix — that's Ollama's
        // OpenAI-compat mode and it lives at a different path. The brain's
        // Ollama adapter assumes root + /api/*, so matching that here
        // means test_llm_connection tests the exact URL the brain will
        // actually hit.
        "ollama" => "http://localhost:11434".to_string(),
        _ => "https://api.openai.com/v1".to_string(),
    }
}

fn default_model(provider: &str) -> String {
    match provider {
        "anthropic" => "claude-3-5-haiku-latest".to_string(),
        "ollama" => "llama3".to_string(),
        _ => "gpt-4o-mini".to_string(),
    }
}

/// Scrub API keys from any string (error bodies, logs).
/// Matches OpenAI (sk-...), Anthropic (sk-ant-...), bearer tokens.
///
/// Implementation: a hand-rolled scanner. We intentionally avoid pulling
/// in a regex crate so the build-time footprint stays small and we don't
/// add unaudited code to the security-critical redaction path.
pub fn redact(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    let bytes = s.as_bytes();
    let mut i = 0;
    while i < bytes.len() {
        // "sk-..." — any run starting with sk- of length >= 10 becomes REDACTED.
        if i + 3 <= bytes.len() && bytes[i..i + 3].eq_ignore_ascii_case(b"sk-") {
            let start = i;
            let mut j = i + 3;
            while j < bytes.len() && is_key_char(bytes[j]) {
                j += 1;
            }
            if j - start >= 10 {
                out.push_str("[REDACTED]");
                i = j;
                continue;
            }
        }
        // "Bearer <token>"
        if i + 7 <= bytes.len() && bytes[i..i + 6].eq_ignore_ascii_case(b"bearer") && bytes[i + 6] == b' '
        {
            let mut j = i + 7;
            while j < bytes.len() && bytes[j] == b' ' {
                j += 1;
            }
            let tok_start = j;
            while j < bytes.len() && is_key_char(bytes[j]) {
                j += 1;
            }
            if j - tok_start >= 10 {
                out.push_str("Bearer [REDACTED]");
                i = j;
                continue;
            }
        }
        out.push(bytes[i] as char);
        i += 1;
    }
    out
}

fn is_key_char(b: u8) -> bool {
    b.is_ascii_alphanumeric() || b == b'-' || b == b'_' || b == b'.'
}

#[cfg(test)]
mod tests {
    use super::*;

    // Gap 6 — secure_store round-trip. Uses a temp HOME so the encrypted
    // file store writes to an isolated directory, never the real config.
    #[test]
    #[serial_test::serial(process_home_env_guard)]
    fn keyring_round_trip_mock_backend() {
        let tmp = tempfile::tempdir().expect("tempdir");
        unsafe {
            std::env::set_var("HOME", tmp.path());
            std::env::set_var("XDG_CONFIG_HOME", tmp.path());
        }
        // set + get
        keychain_set("test-account-a", "sk-abc-123").expect("set");
        let got = keychain_get("test-account-a").expect("get");
        assert_eq!(got.as_deref(), Some("sk-abc-123"));
        // overwrite + get returns the new value
        keychain_set("test-account-a", "sk-new").expect("set2");
        assert_eq!(keychain_get("test-account-a").unwrap().as_deref(), Some("sk-new"));
        // delete + get returns None
        keychain_delete("test-account-a").expect("delete");
        assert!(keychain_get("test-account-a").unwrap().is_none());
        // missing entry treated as None, not error
        assert!(keychain_delete("never-set").is_ok());
        drop(tmp);
    }

    #[test]
    fn redact_openai_key() {
        let s = "Authorization: Bearer sk-proj-abc123def456ghi789";
        let r = redact(s);
        assert!(!r.contains("sk-proj-"), "got: {}", r);
        assert!(r.contains("[REDACTED]"));
    }

    #[test]
    fn redact_anthropic_key() {
        let s = "x-api-key: sk-ant-api03-XYZLONGKEY1234567890";
        let r = redact(s);
        assert!(!r.contains("sk-ant-api03"), "got: {}", r);
    }

    #[test]
    fn redact_passthrough_benign() {
        let s = "connection refused";
        assert_eq!(redact(s), "connection refused");
    }

    #[test]
    fn yaml_payload_excludes_api_key() {
        let cfg = AIConfig {
            provider: "openai".to_string(),
            model: "gpt-4o".to_string(),
            base_url: "".to_string(),
            api_key: Some("sk-do-not-persist".to_string()),
            has_api_key: true,
        };
        let payload = YamlPayload {
            provider: cfg.provider.clone(),
            model: cfg.model.clone(),
            base_url: cfg.base_url.clone(),
            has_api_key: true,
            migrated_keychain_probe: true,
        };
        let s = serde_yaml::to_string(&payload).unwrap();
        assert!(!s.contains("sk-do-not-persist"), "yaml leaked key: {}", s);
        // YAML IS allowed to contain the substring "api_key" now — we
        // serialize the cached has_api_key boolean flag. The assertion
        // must still reject an actual secret. Check for raw-key-looking
        // patterns instead of any substring match.
        assert!(!s.contains("api_key: \"sk-"), "yaml looks like it leaked a raw key: {}", s);
        assert!(!s.contains("api_key: sk-"), "yaml looks like it leaked a raw key: {}", s);
    }

    #[test]
    fn default_base_url_known_providers() {
        assert!(default_base_url("openai").contains("openai.com"));
        assert!(default_base_url("anthropic").contains("anthropic.com"));
        assert!(default_base_url("ollama").contains("11434"));
    }
}

// E2E round-trip regression (Phase 2 / Gap 5). In its own file for
// clarity. Uses the keyring mock backend + a wiremock HTTP server so
// `cargo test` can run it without network or a real keychain.
#[cfg(test)]
#[path = "ai_config_e2e_test.rs"]
mod e2e;

#[cfg(test)]
mod validation_tests {
    use super::*;

    fn cfg(provider: &str, model: &str, base_url: &str) -> AIConfig {
        AIConfig {
            provider: provider.to_string(),
            model: model.to_string(),
            base_url: base_url.to_string(),
            api_key: None,
            has_api_key: false,
        }
    }

    #[test]
    fn valid_config_passes() {
        let c = cfg("openai", "gpt-4o-mini", "https://api.openai.com/v1");
        assert!(validate_ai_config(&c).is_ok());
    }

    #[test]
    fn empty_base_url_is_ok() {
        // Users may leave base_url blank to use provider defaults.
        let c = cfg("openai", "gpt-4o-mini", "");
        assert!(validate_ai_config(&c).is_ok());
    }

    #[test]
    fn invalid_provider_is_rejected() {
        let c = cfg("gemini", "gemini-pro", "");
        let err = validate_ai_config(&c).expect_err("expected rejection");
        assert!(err.contains("invalid provider"), "got: {}", err);
    }

    #[test]
    fn empty_model_is_rejected() {
        let c = cfg("openai", "   ", "");
        let err = validate_ai_config(&c).expect_err("expected rejection");
        assert!(err.contains("model must not be empty"), "got: {}", err);
    }

    #[test]
    fn overlong_model_is_rejected() {
        let c = cfg("openai", &"x".repeat(101), "");
        let err = validate_ai_config(&c).expect_err("expected rejection");
        assert!(err.contains("model name too long"), "got: {}", err);
    }

    #[test]
    fn malformed_base_url_is_rejected() {
        let c = cfg("openai", "gpt-4o-mini", "not a url");
        let err = validate_ai_config(&c).expect_err("expected rejection");
        assert!(err.contains("invalid base_url"), "got: {}", err);
    }
}

#[cfg(test)]
mod env_lookup_tests {
    use super::*;
    use std::sync::Mutex;

    // serde tests must serialize on env-var access; cargo test runs them
    // in parallel by default. A module-level mutex keeps them sequential.
    static ENV_LOCK: Mutex<()> = Mutex::new(());

    fn with_env<F: FnOnce()>(vars: &[(&str, Option<&str>)], body: F) {
        let _g = ENV_LOCK.lock().unwrap();
        let saved: Vec<(String, Option<String>)> = vars
            .iter()
            .map(|(k, _)| ((*k).to_string(), std::env::var(*k).ok()))
            .collect();
        for (k, v) in vars {
            match v {
                Some(val) => std::env::set_var(k, val),
                None => std::env::remove_var(k),
            }
        }
        let r = std::panic::catch_unwind(std::panic::AssertUnwindSafe(body));
        for (k, v) in saved {
            match v {
                Some(val) => std::env::set_var(&k, val),
                None => std::env::remove_var(&k),
            }
        }
        if let Err(e) = r { std::panic::resume_unwind(e); }
    }

    #[test]
    fn provider_env_key_finds_openai_key_for_openai_provider() {
        with_env(
            &[("OPENAI_API_KEY", Some("sk-test-123")), ("ANTHROPIC_API_KEY", None), ("TOGETHER_API_KEY", None), ("GROQ_API_KEY", None)],
            || {
                let key = provider_env_key("openai", "");
                assert_eq!(key.as_deref(), Some("sk-test-123"));
            },
        );
    }

    #[test]
    fn provider_env_key_finds_together_key_when_base_url_matches() {
        with_env(
            &[("OPENAI_API_KEY", None), ("ANTHROPIC_API_KEY", None), ("TOGETHER_API_KEY", Some("tg-test-abc")), ("GROQ_API_KEY", None)],
            || {
                let key = provider_env_key("custom", "https://api.together.xyz/v1");
                assert_eq!(key.as_deref(), Some("tg-test-abc"));
            },
        );
    }

    #[test]
    fn provider_env_key_finds_groq_key_when_base_url_matches() {
        with_env(
            &[("OPENAI_API_KEY", None), ("ANTHROPIC_API_KEY", None), ("TOGETHER_API_KEY", None), ("GROQ_API_KEY", Some("gsk-test-xyz"))],
            || {
                let key = provider_env_key("custom", "https://api.groq.com/openai/v1");
                assert_eq!(key.as_deref(), Some("gsk-test-xyz"));
            },
        );
    }

    #[test]
    fn provider_env_key_does_not_cross_match_custom_providers() {
        // TOGETHER_API_KEY set, but base_url is groq — must NOT return TOGETHER.
        with_env(
            &[("OPENAI_API_KEY", None), ("ANTHROPIC_API_KEY", None), ("TOGETHER_API_KEY", Some("tg-test")), ("GROQ_API_KEY", None)],
            || {
                let key = provider_env_key("custom", "https://api.groq.com/openai/v1");
                assert_eq!(key, None);
            },
        );
    }

    #[test]
    fn provider_env_key_returns_none_when_no_env_set() {
        with_env(
            &[("OPENAI_API_KEY", None), ("ANTHROPIC_API_KEY", None), ("TOGETHER_API_KEY", None), ("GROQ_API_KEY", None)],
            || {
                assert_eq!(provider_env_key("openai", ""), None);
                assert_eq!(provider_env_key("custom", "https://api.together.xyz/v1"), None);
            },
        );
    }

    #[test]
    fn provider_env_key_treats_empty_env_as_unset() {
        // OPENAI_API_KEY="" should be treated as unset, not as a literal empty key.
        with_env(
            &[("OPENAI_API_KEY", Some("")), ("ANTHROPIC_API_KEY", None), ("TOGETHER_API_KEY", None), ("GROQ_API_KEY", None)],
            || {
                assert_eq!(provider_env_key("openai", ""), None);
            },
        );
    }
}
