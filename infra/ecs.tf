resource "aws_ecs_cluster" "app" {
  name = "doc-provenance"
}

resource "aws_security_group" "task" {
  name_prefix = "doc-provenance-"
  description = "DocProvenance test jobs; no inbound rules"
  vpc_id      = local.task_vpc_id

  lifecycle {
    precondition {
      condition = local.isolated_test ? (var.vpc_id == null && length(var.private_subnet_ids) == 0) : (
        var.vpc_id != null && length(var.private_subnet_ids) > 0
      )
      error_message = "既存VPCとサブネット、または専用試験VPCのAZを指定してください。"
    }
  }
}

resource "aws_vpc_security_group_egress_rule" "http" {
  for_each          = toset(["80", "443"])
  security_group_id = aws_security_group.task.id
  description       = "AWS APIs and application-checked public certificate or C2PA endpoints"
  ip_protocol       = "tcp"
  from_port         = tonumber(each.value)
  to_port           = tonumber(each.value)
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_cloudwatch_log_group" "app" {
  name              = "/ecs/doc-provenance"
  retention_in_days = 14
}

resource "aws_ecs_task_definition" "app" {
  count                    = var.image_digest == null ? 0 : 1
  family                   = "doc-provenance"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 1024
  memory                   = 2048
  execution_role_arn       = aws_iam_role.execution.arn
  task_role_arn            = aws_iam_role.job.arn
  skip_destroy             = true

  lifecycle {
    create_before_destroy = true
  }

  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "ARM64"
  }

  volume {
    name = "work"
  }

  container_definitions = jsonencode([{
    name                   = "doc-provenance-job"
    image                  = "${aws_ecr_repository.app.repository_url}@${var.image_digest}"
    essential              = true
    entryPoint             = ["/usr/local/bin/doc-provenance-job"]
    user                   = "65532:65532"
    readonlyRootFilesystem = true
    stopTimeout            = 30
    portMappings           = []
    systemControls         = []
    volumesFrom            = []
    linuxParameters = {
      initProcessEnabled = true
      capabilities       = { add = [], drop = ["ALL"] }
    }
    mountPoints = [{
      sourceVolume  = "work"
      containerPath = "/work"
      readOnly      = false
    }]
    environment = [
      { name = "AWS_REGION", value = var.region },
      { name = "DOCPROV_INPUT_BUCKET", value = aws_s3_bucket.objects["input"].bucket },
      { name = "DOCPROV_OUTPUT_BUCKET", value = aws_s3_bucket.objects["output"].bucket },
      { name = "DOCPROV_INPUT_PREFIX", value = "input/" },
      { name = "DOCPROV_OUTPUT_PREFIX", value = "result/" },
      { name = "DOCPROV_IMAGE_DIGEST", value = var.image_digest },
      { name = "TMPDIR", value = "/work" },
    ]
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        "awslogs-group"         = aws_cloudwatch_log_group.app.name
        "awslogs-region"        = var.region
        "awslogs-stream-prefix" = "job"
      }
    }
  }])

  depends_on = [
    aws_iam_role_policy.execution,
    aws_iam_role_policy.job,
    aws_s3_bucket_versioning.objects,
    aws_s3_bucket_policy.objects,
  ]
}

output "repository_url" {
  value = aws_ecr_repository.app.repository_url
}

output "cluster_arn" {
  value = aws_ecs_cluster.app.arn
}

output "task_definition_arn" {
  value = one(aws_ecs_task_definition.app[*].arn)
}

output "operator_policy_arn" {
  value = one(aws_iam_policy.operator[*].arn)
}

output "input_bucket" {
  value = aws_s3_bucket.objects["input"].bucket
}

output "output_bucket" {
  value = aws_s3_bucket.objects["output"].bucket
}

output "network_configuration" {
  value = {
    awsvpcConfiguration = {
      subnets        = sort(tolist(local.task_subnet_ids))
      securityGroups = [aws_security_group.task.id]
      assignPublicIp = "DISABLED"
    }
  }
}
