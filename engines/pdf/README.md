# PDF電子署名ワーカー

DocProvenanceのGo CLIが、Java 21上のDSS 6.5.1とPDFBoxにPDF電子署名の検証を依頼する。PAdES Baseline B-BとB-Tを初期対象とし、DSSの判定と現行版の状態を別々に返す。署名者用とタイムスタンプ局用の信頼アンカーは用途を分けて確認する。

## ビルドと受け入れ試験

このディレクトリで次を実行する。公開DSSテストJARと、試験時に作るCA・署名・RFC 3161タイムスタンプを使う。試験で外部に接続するのはMavenの依存取得のみ。署名済みのCRLとOCSP応答は試験コードがワーカーの標準入力へ返す。

```sh
mvn -B -ntp package dependency:copy-dependencies -DincludeScope=test
python3 test_engine.py 'target/classes:target/test-classes:target/dependency/*' \
  target/dependency/dss-pades-6.5.1-tests.jar
```

配布に必要なのは本体JARと実行時依存JAR。コンテナでは、以下の手順で作った本体JARを `/opt/doc-provenance/pdf/pdf-engine-0.1.0.jar`、依存JARを `/opt/doc-provenance/pdf/lib/`、ランチャーを `/usr/local/bin/doc-provenance-pdf` に配置する。Javaは `/opt/java/openjdk/bin/java` に配置し、`/work` を非rootユーザーに書き込み可能にする。

```sh
mvn -B -ntp -Dmaven.test.skip=true package dependency:copy-dependencies \
  -DincludeScope=runtime -DoutputDirectory=target/lib
```

ランチャーは環境変数を消去してJVMを起動する。ネットワーク取得はGo親プロセスにNDJSONで依頼する。実証憑を扱う前のパーサー隔離は [設計書](../../design.md) に従う。

信頼設定を渡す場合は、`pdf_signer_roots` と `pdf_tsa_roots` にPEM形式のCA証明書を文字列配列で指定する。設定がない場合も署名を抽出するが、署名者の信頼は成立しない。
