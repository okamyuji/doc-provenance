# AWS検証環境

非機密のテスト証憑を対象に、ECRとECS Fargateの単発実行環境を構成する。既存のプライベートVPC・サブネット、または専用の隔離試験VPCを使用する。サブネットからAmazon ECR、S3、CloudWatch Logsへ接続でき、仕様上必要な外部検証先へ承認済みの経路で接続できることを運用側で確認する。構成を出力する `network_configuration` ではタスクにパブリックIPを割り当てず、セキュリティグループの受信ルールも作成しない。起動担当者はこの構成を使用する。IAMポリシーによるサブネットとパブリックIP設定の強制は利用しない。 [Fargateのネットワーク](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/fargate-task-networking.html)

## 認証とネットワークの境界

- **手動実行**。運用担当者はIAMで許可されたS3への投入とECSの `RunTask` を使う。Fargateタスクはプライベートサブネットに配置し、受信ポートを設けない。 [ECS RunTask](https://docs.aws.amazon.com/AmazonECS/latest/APIReference/API_RunTask.html)
- **タスクからAWSサービスへの接続**。インターネット経由のAWS通信を避ける構成では、ECR API・ECR Docker・CloudWatch Logsのインターフェイスエンドポイントと、S3のゲートウェイエンドポイントを使用する。外部マニフェストやOCSPの照会には、用途と宛先を制御した外向き通信の経路が別途必要になる。 [ECRのVPCエンドポイント](https://docs.aws.amazon.com/AmazonECR/latest/userguide/vpc-endpoints.html) · [Fargateのネットワーク](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/fargate-task-networking.html)
- **審査システムとAPI連携する場合**。API Gatewayで認証・認可を行い、受付処理から単発タスクを起動する。受付サービスをVPC内に置く場合はVPC Linkで接続する。利用者が社内ネットワークから接続する場合は、プライベートREST APIとVPCエンドポイントを使う構成も選べる。 [API Gatewayのプライベート統合](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-develop-integrations-private.html) · [プライベートREST API](https://docs.aws.amazon.com/whitepapers/latest/best-practices-api-gateway-private-apis-integration/rest-api.html)

## 構成とデプロイ

1. Terraformのステート保管先とAWS認証プロファイルを運用要件に合わせて選ぶ。AWSリージョン、既存のVPCとサブネット、アカウント間で一意になるバケット名を引数または管理下のtfvarsで指定する。
2. `image_digest` を設定せず、`terraform -chdir=infra init`、`terraform -chdir=infra plan`、承認済み計画の適用を行う。ECRと検証基盤が作成される。
3. リリースイメージを `linux/arm64` でビルドし、`repository_url` が示すECRへ運用側の公開権限で登録する。コンテナには `/usr/local/bin/doc-provenance` と `/usr/local/bin/doc-provenance-job` を入れる。ルートFSは読み取り専用で、イメージ作成時に `/work` を `65532:65532` が書ける権限で作成し、`VOLUME ["/work"]` を定義して作業領域の所有権を引き継ぐ。 [ECSのバインドマウント](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/bind-mounts.html)
4. ECRで確認した `sha256:...` を `image_digest` に指定して次の計画を適用する。実行に使うイメージはdigestで固定され、ジョブはECSメタデータのコンテナイメージ参照との一致を確認する。 `operator_policy_arn` のポリシーを所定の運用ロールに組織のIAM管理手順で付与する。

イメージ更新時は新しいタスク定義を登録し、旧リビジョンをロールバック用に保持する。運用ポリシーが許可する起動対象は現在のリビジョンに更新される。

タスクの実行ロールは指定ECRの読み取りと専用ロググループへの出力を行う。アプリのタスクロールは入力プレフィックス内の指定バージョンの取得と結果プレフィックスへの条件付き作成を行う。結果の削除は運用上別の権限で管理し、再実行での照合が必要な期間は保存する。クラウドの入力・結果バケットはバージョニング、公開アクセス遮断、SSE-S3を有効にする。CloudWatch Logsの保持は14日。 [S3の条件付き書き込み](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes-enforce.html)

## 専用の隔離試験VPC

既存の専用サブネットがない場合は `isolated_test_az` を指定する。例として東京の `ap-northeast-1c` を使う。Terraformは専用VPC、パブリックIPを自動割り当てしないサブネット、専用ルートテーブル、ECR API・ECR Docker・CloudWatch Logsのインターフェイスエンドポイント、S3のゲートウェイエンドポイントを作る。エンドポイントのHTTPS受信元は試験タスクのセキュリティグループに絞る。既存環境から切り替える場合は、適用前にネットワーク以外への影響をplanで確認する。

この構成は外部インターネットへのデフォルト経路を持たない。非機密のテスト証憑で、認証済みの投入、単発タスク、結果回収を実行する。OCSPや外部マニフェストの実取得は、運用上承認された送信経路を持つ環境で検証する。インターフェイスエンドポイントはプロビジョニング中に時間料金とデータ処理料金が発生する。 [PrivateLink料金](https://aws.amazon.com/privatelink/pricing/)

## 手動実行と結果回収

入力PDFと必要なサイドカーは入力バケットの `input/` 配下に登録し、S3の各 `VersionId` を記録する。次のジョブ要求を作り、その要求も `input/` 配下に登録する。`trust_config` は省略可能な識別子で、指定時はイメージ内の `/etc/doc-provenance/trust/<識別子>.json` を使う。サイドカーがある項目には `sidecar_key` と `sidecar_version_id` を両方指定する。

```json
{
  "schema_version": 1,
  "run_id": "12345678-1234-4234-8234-123456789012",
  "inputs": [
    {"id": "example", "key": "input/evidence/example.pdf", "version_id": "<VersionId>"}
  ]
}
```

要求のキー・版・実行IDを次のコンテナオーバーライドへ渡す。

```json
{
  "containerOverrides": [
    {
      "name": "doc-provenance-job",
      "command": [
        "--request-key", "input/requests/example.json",
        "--request-version", "<VersionId>",
        "--run-id", "12345678-1234-4234-8234-123456789012"
      ]
    }
  ]
}
```

```sh
terraform -chdir=infra output -json network_configuration > task-network.json
aws ecs run-task --launch-type FARGATE --platform-version 1.4.0 --disable-execute-command \
  --cluster "$(terraform -chdir=infra output -raw cluster_arn)" \
  --task-definition "$(terraform -chdir=infra output -raw task_definition_arn)" \
  --network-configuration file://task-network.json \
  --overrides file://task-overrides.json
```

起動応答の `failures` が空であることを確認し、返されたタスクARNでジョブ終了と診断コードを確認する。結果は出力バケットの `result/<実行ID>.json` から回収する。既存結果を再利用するときは、運用者が結果をローカルに取得し、元の投入情報から照合する。要求ハッシュは入力バケット名・要求キー・要求のVersionIdを、この順にUTF-8のバイト長とコロンで区切って連結した値のSHA-256。信頼設定のハッシュはイメージ内で指定した設定ファイルのSHA-256で、未指定時は空ファイルのSHA-256を使う。

```sh
doc-provenance-job check-result result.json "$REQUEST_HASH" "$IMAGE_DIGEST" "$TRUST_HASH"
```

このコマンドは完全な結果に記録された3値が一致した場合に成功する。 [ECS RunTask](https://docs.aws.amazon.com/AmazonECS/latest/APIReference/API_RunTask.html)

このタスク内ではパーサーとAWSクライアントがタスクの実行境界を共有する。実証憑への適用前に設計書のネットワーク・資格情報・証憑の隔離条件を満たすことを確認する。 [ECSタスクのIAMロール](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/task-iam-roles.html)

## AWSを使わない検証

```sh
terraform -chdir=infra fmt -recursive -check
terraform -chdir=infra init -backend=false
terraform -chdir=infra validate
terraform -chdir=infra test
```

`terraform test` はモックプロバイダーでブートストラップ、digest固定、非公開バケット、S3結果書き込み条件を確認する。
