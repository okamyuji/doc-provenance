terraform {
  required_version = ">= 1.7.0, < 2.0"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "= 6.53.0"
    }
  }
}

provider "aws" {
  region = var.region
}

variable "region" {
  type        = string
  description = "同じアカウント内の検証環境を構築するAWSリージョン。"
}
