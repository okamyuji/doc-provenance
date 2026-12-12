use std::{
    fs::File,
    io::{self, BufRead, BufReader, Cursor, Read, Write},
    path::{Path, PathBuf},
    sync::{
        Arc, Mutex,
        atomic::{AtomicU8, Ordering},
    },
};

use base64::{Engine as _, engine::general_purpose::STANDARD};
use c2pa::{
    Context, Error as C2paError, ProgressPhase, Reader, Settings, ValidationState,
    http::{HttpResolverError, SyncHttpResolver, http},
    settings::{TrustAnchor, TrustListKind},
};
use serde::{Deserialize, Serialize};

const ENGINE: &str = "c2pa-rs-0.92.8-docprovenance.1";
const PDF: &str = "application/pdf";
const MIB: u64 = 1 << 20;
type Input = BufReader<io::Stdin>;

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Verify {
    #[serde(rename = "type")]
    kind: String,
    version: u8,
    path: PathBuf,
    manifest_path: Option<PathBuf>,
    trust_config: Option<PathBuf>,
    verification_time: String,
}

#[derive(Default, Deserialize)]
struct TrustConfiguration {
    #[serde(default)]
    c2pa_signer_roots: Vec<String>,
    #[serde(default)]
    c2pa_tsa_roots: Vec<String>,
}

#[derive(Serialize)]
struct ResultMessage {
    #[serde(rename = "type")]
    kind: &'static str,
    version: u8,
    engine_version: &'static str,
    stage: &'static str,
    binding: &'static str,
    chain: &'static str,
    codes: Vec<String>,
}

impl ResultMessage {
    fn outcome(stage: &'static str, code: &str) -> Self {
        Self {
            kind: "result",
            version: 1,
            engine_version: ENGINE,
            stage,
            binding: "unknown",
            chain: "unknown",
            codes: vec![code.to_owned()],
        }
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Fetched {
    #[serde(rename = "type")]
    kind: String,
    version: u8,
    ok: bool,
    body: Option<String>,
}

struct Broker {
    input: Arc<Mutex<Input>>,
    purpose: Arc<AtomicU8>,
}

impl SyncHttpResolver for Broker {
    fn http_resolve(
        &self,
        request: http::Request<Vec<u8>>,
    ) -> Result<http::Response<Box<dyn Read>>, HttpResolverError> {
        let purpose = match self.purpose.swap(0, Ordering::Relaxed) {
            1 => "manifest",
            2 => "ocsp",
            _ => return Err(io::Error::other("unclassified network request").into()),
        };
        let mut input = self
            .input
            .lock()
            .map_err(|_| io::Error::other("fetch protocol failed"))?;
        let content_type = request
            .headers()
            .get(http::header::CONTENT_TYPE)
            .and_then(|value| value.to_str().ok())
            .unwrap_or("");
        write_message(&serde_json::json!({
            "type":"fetch", "version":1, "purpose":purpose, "method":request.method().as_str(),
            "url":request.uri().to_string(), "content_type":content_type,
            "body":STANDARD.encode(request.body())
        }))?;
        let response: Fetched = read_message(&mut *input, 12 * MIB)?;
        if response.kind != "fetched" || response.version != 1 || !response.ok {
            return Err(io::Error::other("external resource unavailable").into());
        }
        let decoded = STANDARD
            .decode(response.body.unwrap_or_default())
            .map_err(|_| io::Error::other("invalid fetch encoding"))?;
        if decoded.len() > 8 * MIB as usize {
            return Err(io::Error::other("oversized external resource").into());
        }
        let body = Box::new(Cursor::new(decoded)) as Box<dyn Read>;
        Ok(http::Response::new(body))
    }
}

fn read_message<T: serde::de::DeserializeOwned>(
    source: &mut impl BufRead,
    limit: u64,
) -> io::Result<T> {
    let mut data = Vec::new();
    source.take(limit + 1).read_until(b'\n', &mut data)?;
    if data.len() as u64 > limit || !data.ends_with(b"\n") {
        return Err(io::Error::other("invalid protocol frame"));
    }
    serde_json::from_slice(&data).map_err(io::Error::other)
}

fn write_message(value: &impl Serialize) -> io::Result<()> {
    let mut out = io::stdout().lock();
    serde_json::to_writer(&mut out, value).map_err(io::Error::other)?;
    out.write_all(b"\n")?;
    out.flush()
}

fn read_file(path: &Path, limit: u64) -> io::Result<Vec<u8>> {
    if !path.is_absolute() || !path.metadata()?.is_file() {
        return Err(io::Error::other("invalid input path"));
    }
    let mut data = Vec::new();
    File::open(path)?.take(limit + 1).read_to_end(&mut data)?;
    if data.len() as u64 > limit {
        return Err(io::Error::other("oversized input"));
    }
    Ok(data)
}

fn context(input: Arc<Mutex<Input>>, policy: Option<&Path>) -> io::Result<Context> {
    let mut settings = Settings::default();
    settings.verify.ocsp_fetch = true;
    settings.verify.max_manifest_response_size = 8 * MIB;
    settings.core.allow_redirects = false;
    if let Some(path) = policy {
        let data = read_file(path, MIB)?;
        let config: TrustConfiguration = serde_json::from_slice(&data).map_err(io::Error::other)?;
        let mut anchors = Vec::new();
        for (trust_kind, roots) in [
            (TrustListKind::Manifest, config.c2pa_signer_roots),
            (TrustListKind::TSA, config.c2pa_tsa_roots),
        ] {
            if !roots.is_empty() {
                anchors.push(TrustAnchor {
                    trust_kind,
                    trust_anchors: roots.join("\n"),
                    ..TrustAnchor::default()
                });
            }
        }
        if !anchors.is_empty() {
            settings.trust.anchors = Some(anchors);
        }
    }
    let purpose = Arc::new(AtomicU8::new(0));
    let callback_purpose = Arc::clone(&purpose);
    Ok(Context::new()
        .with_settings(settings)
        .map_err(|_| io::Error::other("invalid trust settings"))?
        .with_resolver(Broker { input, purpose })
        .with_progress_callback(move |phase, _, _| {
            callback_purpose.store(
                match phase {
                    ProgressPhase::FetchingRemoteManifest => 1,
                    ProgressPhase::FetchingOCSP => 2,
                    _ => 0,
                },
                Ordering::Relaxed,
            );
            true
        }))
}

fn inspect_reader(reader: Reader) -> ResultMessage {
    let Some(status) = reader
        .validation_results()
        .and_then(|results| results.active_manifest())
    else {
        return ResultMessage::outcome("blocked", "c2pa_missing_validation_results");
    };
    let mut output = ResultMessage {
        kind: "result",
        version: 1,
        engine_version: ENGINE,
        stage: "valid",
        binding: "unknown",
        chain: "unknown",
        codes: status
            .success
            .iter()
            .chain(&status.informational)
            .chain(&status.failure)
            .map(|status| status.code().to_owned())
            .collect(),
    };
    // Section 14.8.2 uses a claim status for an expired signing credential.
    if status
        .failure
        .iter()
        .any(|entry| entry.code() == "signingCredential.expired")
    {
        output
            .codes
            .push("claimSignature.outsideValidity".to_owned());
    }
    output.codes.sort_unstable();
    output.codes.dedup();
    if status
        .success
        .iter()
        .any(|val| val.code() == "assertion.dataHash.match")
    {
        output.binding = "matched";
    }
    if status
        .failure
        .iter()
        .any(|val| val.code() == "assertion.dataHash.mismatch")
    {
        output.binding = "mismatch";
    }
    match reader.validation_state() {
        ValidationState::Trusted => output.chain = "trusted",
        ValidationState::Invalid => output.stage = "invalid",
        ValidationState::Valid => {}
    }
    if output.stage == "valid" && output.binding == "unknown" {
        output.stage = "blocked";
    }
    output
}

fn inspect_error(error: C2paError) -> ResultMessage {
    match error {
        C2paError::JumbfNotFound => ResultMessage::outcome("missing", "manifest_not_found"),
        C2paError::RemoteManifestUrl(_) | C2paError::RemoteManifestFetch(_) => {
            ResultMessage::outcome("blocked", "manifest.inaccessible")
        }
        C2paError::NotImplemented(_) | C2paError::PdfReadError => {
            ResultMessage::outcome("blocked", "c2pa_pdf_unsupported")
        }
        _ => ResultMessage::outcome("blocked", "c2pa_verification_unavailable"),
    }
}

fn inspect(request: Verify, input: Arc<Mutex<Input>>) -> io::Result<ResultMessage> {
    if request.kind != "verify"
        || request.version != 1
        || !c2pa::set_doc_provenance_verification_time(&request.verification_time)
    {
        return Err(io::Error::other("invalid verify request"));
    }
    let document = read_file(&request.path, 64 * MIB)?;
    let mut result = Reader::from_context(context(
        Arc::clone(&input),
        request.trust_config.as_deref(),
    )?)
    .with_stream(PDF, Cursor::new(&document));
    if matches!(result.as_ref(), Err(C2paError::JumbfNotFound))
        && let Some(path) = request.manifest_path
    {
        let manifest = read_file(&path, 8 * MIB)?;
        result = Reader::from_context(context(input, request.trust_config.as_deref())?)
            .with_manifest_data_and_stream(&manifest, PDF, Cursor::new(&document));
    }
    Ok(match result {
        Ok(reader) => inspect_reader(reader),
        Err(error) => inspect_error(error),
    })
}

fn main() -> io::Result<()> {
    let mut source = BufReader::new(io::stdin());
    let request = read_message(&mut source, MIB)?;
    let result = inspect(request, Arc::new(Mutex::new(source)))?;
    write_message(&result)
}
