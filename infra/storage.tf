resource "aws_ecr_repository" "app" {
  name                 = "doc-provenance"
  image_tag_mutability = "IMMUTABLE"

  image_scanning_configuration {
    scan_on_push = true
  }
}

locals {
  bucket_names = {
    input  = "${var.bucket_prefix}-input"
    output = "${var.bucket_prefix}-output"
  }
}

resource "aws_s3_bucket" "objects" {
  for_each = local.bucket_names
  bucket   = each.value
}

resource "aws_s3_bucket_public_access_block" "private" {
  for_each = aws_s3_bucket.objects
  bucket   = each.value.id

  block_public_acls       = true
  ignore_public_acls      = true
  block_public_policy     = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_ownership_controls" "owner" {
  for_each = aws_s3_bucket.objects
  bucket   = each.value.id

  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}

resource "aws_s3_bucket_versioning" "objects" {
  for_each = aws_s3_bucket.objects
  bucket   = each.value.id

  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "objects" {
  for_each = aws_s3_bucket.objects
  bucket   = each.value.id

  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_policy" "objects" {
  for_each = aws_s3_bucket.objects
  bucket   = each.value.id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = concat(
      [{
        Sid       = "DenyInsecureTransport"
        Effect    = "Deny"
        Principal = "*"
        Action    = "s3:*"
        Resource  = [each.value.arn, "${each.value.arn}/*"]
        Condition = {
          Bool = { "aws:SecureTransport" = "false" }
        }
      }],
      each.key == "output" ? [{
        Sid       = "RequireConditionalResultCreate"
        Effect    = "Deny"
        Principal = "*"
        Action    = "s3:PutObject"
        Resource  = ["${each.value.arn}/result/*"]
        Condition = {
          StringNotEquals = { "s3:if-none-match" = "*" }
        }
      }] : [],
    )
  })
}
