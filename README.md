# DocProvenance

DocProvenanceはPDFのC2PA来歴とPAdES電子署名を検証するGo製CLIです。法人審査・信用保険・ファイナンスの与信管理で、担当者向けのテキストとシステム連携向けのJSONを出力します。署名・来歴・発行元の信頼は証憑ごとに確認し、与信判断は審査側で行います。

[要件](requirements.md) · [設計・ADR・ユーザーストーリー](design.md) · [AWS実行手順](infra/README.md) · [MITライセンス](LICENSE)

## クイックスタート

Go 1.27.5が必要です。リポジトリのルートでCLIをビルドします。

```sh
go build -o /tmp/doc-provenance ./cmd/doc-provenance
/tmp/doc-provenance verify evidence-a.pdf evidence-b.pdf
/tmp/doc-provenance verify --format=json evidence.pdf
/tmp/doc-provenance verify --format=json - < evidence.pdf
```

実際のC2PA・PAdES検証にはワーカーが必要です。[C2PAワーカー](engines/c2pa/README.md)と[DSSワーカー](engines/pdf/README.md)をセットアップし、実行ファイルの絶対パスをそれぞれ `DOCPROV_C2PA_ENGINE` と `DOCPROV_PDF_ENGINE` に設定します。コンテナで両方を使う手順は下記の「AWS・コンテナで実行」を参照してください。

承認した信頼アンカーの設定は `--trust-config PATH` で指定します。オプションは入力パスより前に置きます。

## コンポーネント

```mermaid
flowchart LR
    User["CLI利用者・連携システム"] -->|"PDFのパス・標準入力"| CLI
    Operator["AWS運用担当者"] -->|"IAM認証で投入"| Input[("S3 入力バケット")]
    Operator -->|"IAM認証で RunTask"| Job
    Input -->|"指定バージョンの入力を取得"| Job
    subgraph Runtime["検査コンポーネント"]
        Job["Fargateジョブ起動ラッパー"] --> CLI["Go CLI"]
        CLI -->|"NDJSON"| C2PA["C2PAワーカー<br/>Rust・CAI SDK"]
        CLI -->|"NDJSON"| PDF["PAdESワーカー<br/>Java・DSS"]
    end
    CLI -->|"テキスト・JSON"| User
    CLI -->|"検査結果JSON"| Job
    Job -->|"同一実行IDへの上書きを拒否"| Output[("S3 結果バケット")]
```

CLIは一時領域へPDFを取り込み、ワーカーごとの結果を一つのレポートにまとめます。外部マニフェストや失効情報の取得要求はGo側の通信ポリシーを通ります。Fargateは受信ポートとパブリックIPを持たず、専用構成ではVPCエンドポイントから必要なAWSサービスへ接続します。

## 結果の読み方

| 終了コード | 意味 |
| --- | --- |
| `0` | 予定した検査の結果を報告できた |
| `1` | 入出力エラー、未対応形式、ワーカー起動失敗、または報告未完了 |
| `2` | 引数または設定のエラー |
| `130` | 対話割り込み |

終了コードが `0` の場合も、各証憑の署名状態や発行元の信頼を確認してください。ワーカーを起動できない場合は該当する検査が `not_checked` となり、取得できた他方の結果も出力します。

PDF電子署名の初期対象はPAdES Baseline B-BとB-Tです。C2PAは[技術仕様2.5](https://spec.c2pa.org/specifications/specifications/2.5/specs/C2PA_Specification.html)に基づき、PDFの文書レベルのマニフェストを扱います。[C2PAワーカーの対応範囲](engines/c2pa/README.md)に、C2PAとPAdESの共存や暗号化PDFなどの未確認項目を記載しています。適合性認証は取得していません。

## AWS・コンテナで実行

Docker、Go 1.27.5、JDK 21、Mavenを用意して、ARM64イメージを作ります。

```sh
sh scripts/build-c2pa-arm64.sh
sh scripts/build-image.sh doc-provenance:local .quality/c2pa-linux/build/doc-provenance-c2pa
```

[TerraformとFargateの実行手順](infra/README.md)には、イメージdigestの固定、IAMロール、S3の入力バージョンと結果回収の手順があります。実証憑を使う前に、[設計書の隔離要件](design.md)と運用側の信頼設定を確認してください。

## 開発と検証

Goのチェックツールをインストールし、このクローンにコミット前フックを有効にします。ツールが入るGoのbinディレクトリを `PATH` に含めてください。

```sh
go install golang.org/x/vuln/cmd/govulncheck@v1.7.0
go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
go install github.com/go-gremlins/gremlins/cmd/gremlins@v0.9.0
go install github.com/padiazg/go-crap@v0.5.1
git config --local core.hooksPath .githooks
```

コミット時には `go fmt` 相当の書式チェック、`go vet`、`govulncheck`、`staticcheck`、`golangci-lint`、`go test -shuffle=on` を実行します。書式の修正は `go fmt ./...` で行い、修正後のファイルをステージします。GitHub Actionsでも[再利用可能なGoワークフロー](.github/workflows/go-checks.yml)が同じチェックを実行します。

```sh
sh formal/check-tlc.sh
sh formal/check-lean.sh
sh scripts/quality.sh
```

[TLA+のモデル](formal/DocProvenance.tla)はDocker上のTLCで検査します。[Lean 4の証明](formal/Decisions.lean)はGoのテストと同じケースを再現し、結果を照合します。品質スクリプトはGremlinsとgo-crapを使用し、レポートをローカルの `.quality/` へ出力します。

## ライセンス

[MIT License](LICENSE) · Copyright (c) 2026 okamyuji

C2PA SDKとlopdfに適用するパッチに含まれる上流コードには、[上流のライセンス](engines/c2pa/licenses/)が適用されます。DSSなどの外部依存ライブラリには各配布元のライセンスが適用されます。
