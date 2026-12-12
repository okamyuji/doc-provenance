mock_provider "aws" {
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/doc-provenance-mock" }
  }
}

variables {
  region             = "ap-northeast-1"
  vpc_id             = "vpc-0123456789abcdef0"
  private_subnet_ids = ["subnet-0123456789abcdef0"]
  bucket_prefix      = "doc-provenance-test-123456789012"
}

run "prepare_repository" {
  command = plan

  assert {
    condition     = aws_ecr_repository.app.image_tag_mutability == "IMMUTABLE" && length(aws_ecs_task_definition.app) == 0
    error_message = "Bootstrap must create an immutable repository without a runnable task."
  }
}

run "prepare_private_task" {
  command = apply

  variables {
    image_digest = "sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
  }

  assert {
    condition     = output.network_configuration.awsvpcConfiguration.assignPublicIp == "DISABLED"
    error_message = "The task configuration must disable public IP addresses."
  }

  assert {
    condition     = endswith(jsondecode(aws_ecs_task_definition.app[0].container_definitions)[0].image, "@${var.image_digest}") && jsondecode(aws_ecs_task_definition.app[0].container_definitions)[0].readonlyRootFilesystem
    error_message = "The task must pin the image digest and mount its root filesystem read-only."
  }

  assert {
    condition     = alltrue([for b in aws_s3_bucket_public_access_block.private : b.block_public_acls && b.ignore_public_acls && b.block_public_policy && b.restrict_public_buckets])
    error_message = "Every evidence and result bucket must block public access."
  }

  assert {
    condition     = aws_s3_bucket_versioning.objects["input"].versioning_configuration[0].status == "Enabled" && anytrue([for statement in jsondecode(aws_s3_bucket_policy.objects["output"].policy).Statement : try(statement.Effect == "Deny" && statement.Condition.StringNotEquals["s3:if-none-match"] == "*", false)])
    error_message = "Inputs must be versioned and the result policy must deny unguarded overwrites."
  }
}

run "prepare_isolated_network" {
  command = apply

  variables {
    isolated_test_az   = "ap-northeast-1c"
    vpc_id             = null
    private_subnet_ids = []
  }

  assert {
    condition     = !aws_subnet.isolated_test[0].map_public_ip_on_launch && one(output.network_configuration.awsvpcConfiguration.subnets) == aws_subnet.isolated_test[0].id
    error_message = "The isolated task must use the dedicated subnet without a public IP."
  }

  assert {
    condition = (
      toset(keys(aws_vpc_endpoint.interface)) == toset(["ecr.api", "ecr.dkr", "logs"]) &&
      alltrue([for endpoint in aws_vpc_endpoint.interface : endpoint.private_dns_enabled && endpoint.vpc_endpoint_type == "Interface"]) &&
      aws_vpc_endpoint.s3[0].vpc_endpoint_type == "Gateway"
    )
    error_message = "The isolated network must use the ECR, S3, and CloudWatch Logs endpoints."
  }
}
