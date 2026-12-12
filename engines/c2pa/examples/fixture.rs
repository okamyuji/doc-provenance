use std::{env, fs, io::Cursor, path::PathBuf};

use c2pa::{Builder, Context, SigningAlg, create_signer};

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let args: Vec<PathBuf> = env::args_os().skip(1).map(PathBuf::from).collect();
    let [fixtures, output] = args.as_slice() else {
        return Err("usage: fixture CAI_FIXTURE_DIRECTORY OUTPUT_PDF".into());
    };
    let context = Context::new().with_settings(r#"{"verify":{"verify_after_sign":false}}"#)?;
    let mut builder = Builder::from_context(context).with_definition(
        r#"{
            "claim_generator_info": [{"name":"DocProvenance test fixture"}],
            "title":"Non-sensitive PDF specimen",
            "assertions":[
                {"label":"c2pa.actions.v2","data":{"actions":[
                    {"action":"c2pa.created","digitalSourceType":"http://c2pa.org/digitalsourcetype/empty"}
                ]}}
            ]
        }"#,
    )?;
    let signer = create_signer::from_keys(
        &fs::read(fixtures.join("certs/es256.pub"))?,
        &fs::read(fixtures.join("certs/es256.pem"))?,
        SigningAlg::Es256,
        None,
    )?;
    let mut source = Cursor::new(fs::read(fixtures.join("basic-no-xmp.pdf"))?);
    let mut destination = Cursor::new(Vec::new());
    builder.sign(
        signer.as_ref(),
        "application/pdf",
        &mut source,
        &mut destination,
    )?;
    fs::write(output, destination.into_inner())?;
    Ok(())
}
