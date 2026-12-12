data "aws_caller_identity" "current" {}
data "aws_partition" "current" {}

locals {
  account    = data.aws_caller_identity.current.account_id
  partition  = data.aws_partition.current.partition
  ecs_prefix = "arn:${local.partition}:ecs:${var.region}:${local.account}"
  ecs_trust = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ecs-tasks.amazonaws.com" }
      Action    = "sts:AssumeRole"
      Condition = {
        StringEquals = { "aws:SourceAccount" = local.account }
        ArnLike      = { "aws:SourceArn" = "${local.ecs_prefix}:*" }
      }
    }]
  })
}

resource "aws_iam_role" "execution" {
  name_prefix        = "doc-provenance-execution-"
  assume_role_policy = local.ecs_trust
}

resource "aws_iam_role_policy" "execution" {
  name = "pull-image-and-send-logs"
  role = aws_iam_role.execution.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = "ecr:GetAuthorizationToken"
        Resource = "*"
      },
      {
        Effect   = "Allow"
        Action   = ["ecr:BatchCheckLayerAvailability", "ecr:GetDownloadUrlForLayer", "ecr:BatchGetImage"]
        Resource = aws_ecr_repository.app.arn
      },
      {
        Effect   = "Allow"
        Action   = ["logs:CreateLogStream", "logs:PutLogEvents"]
        Resource = "${aws_cloudwatch_log_group.app.arn}:log-stream:job/*"
      },
    ]
  })
}

resource "aws_iam_role" "job" {
  name_prefix        = "doc-provenance-job-"
  assume_role_policy = local.ecs_trust
}

resource "aws_iam_role_policy" "job" {
  name = "evidence-version-read-and-conditional-result-create"
  role = aws_iam_role.job.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = "s3:GetObjectVersion"
        Resource = "${aws_s3_bucket.objects["input"].arn}/input/*"
      },
      {
        Effect   = "Allow"
        Action   = "s3:PutObject"
        Resource = "${aws_s3_bucket.objects["output"].arn}/result/*"
        Condition = {
          StringEquals = { "s3:if-none-match" = "*" }
        }
      },
    ]
  })
}

resource "aws_iam_policy" "operator" {
  count       = var.image_digest == null ? 0 : 1
  name_prefix = "doc-provenance-operator-"
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = "ecs:RunTask"
        Resource = aws_ecs_task_definition.app[0].arn
        Condition = {
          ArnEquals    = { "ecs:cluster" = aws_ecs_cluster.app.arn }
          StringEquals = { "ecs:enable-execute-command" = "false" }
        }
      },
      {
        Effect   = "Allow"
        Action   = "ecs:DescribeTasks"
        Resource = "${local.ecs_prefix}:task/${aws_ecs_cluster.app.name}/*"
      },
      {
        Effect   = "Allow"
        Action   = "iam:PassRole"
        Resource = [aws_iam_role.execution.arn, aws_iam_role.job.arn]
        Condition = {
          StringEquals = { "iam:PassedToService" = "ecs-tasks.amazonaws.com" }
        }
      },
      {
        Effect   = "Allow"
        Action   = "s3:PutObject"
        Resource = "${aws_s3_bucket.objects["input"].arn}/input/*"
      },
      {
        Effect   = "Allow"
        Action   = "s3:GetObject"
        Resource = "${aws_s3_bucket.objects["output"].arn}/result/*"
      },
    ]
  })
}
