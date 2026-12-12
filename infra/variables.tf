variable "bucket_prefix" {
  type        = string
  description = "証憑と結果のS3バケット名に使う、グローバルで一意なプレフィックス。"

  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9-]{1,52}[a-z0-9]$", var.bucket_prefix))
    error_message = "小文字の英数字とハイフンからなる3〜54文字のプレフィックスを指定してください。"
  }
}

variable "vpc_id" {
  type        = string
  default     = null
  description = "既存のプライベート検証VPC。"
}

variable "private_subnet_ids" {
  type        = set(string)
  default     = []
  description = "既存の検証VPCに属するプライベートサブネット。"

  validation {
    condition     = length(var.private_subnet_ids) <= 16
    error_message = "サブネットは16個まで指定できます。"
  }
}

variable "isolated_test_az" {
  type        = string
  default     = null
  description = "指定したAZに専用の試験VPCを作る。既存VPC・サブネット指定と排他的。"
}

variable "image_digest" {
  type        = string
  default     = null
  description = "検証タスクのOCIイメージdigest。初回のECR作成時は空にする。"

  validation {
    condition     = var.image_digest == null || can(regex("^sha256:[0-9a-f]{64}$", var.image_digest))
    error_message = "sha256:に続く64桁の小文字16進数を指定してください。"
  }
}
