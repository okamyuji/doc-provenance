locals {
  isolated_test   = var.isolated_test_az != null
  task_vpc_id     = local.isolated_test ? aws_vpc.isolated_test[0].id : var.vpc_id
  task_subnet_ids = local.isolated_test ? toset([aws_subnet.isolated_test[0].id]) : var.private_subnet_ids
}

resource "aws_vpc" "isolated_test" {
  count = local.isolated_test ? 1 : 0

  cidr_block           = "10.74.0.0/24"
  enable_dns_support   = true
  enable_dns_hostnames = true
  tags                 = { Name = "doc-provenance-isolated-test" }
}

resource "aws_subnet" "isolated_test" {
  count = local.isolated_test ? 1 : 0

  vpc_id                  = aws_vpc.isolated_test[0].id
  availability_zone       = var.isolated_test_az
  cidr_block              = "10.74.0.0/26"
  map_public_ip_on_launch = false
  tags                    = { Name = "doc-provenance-isolated-test" }
}

resource "aws_route_table" "isolated_test" {
  count = local.isolated_test ? 1 : 0

  vpc_id = aws_vpc.isolated_test[0].id
  tags   = { Name = "doc-provenance-isolated-test" }
}

resource "aws_route_table_association" "isolated_test" {
  count = local.isolated_test ? 1 : 0

  route_table_id = aws_route_table.isolated_test[0].id
  subnet_id      = aws_subnet.isolated_test[0].id
}

resource "aws_security_group" "endpoints" {
  count = local.isolated_test ? 1 : 0

  name_prefix = "doc-provenance-endpoints-"
  description = "Private AWS endpoints for DocProvenance test tasks"
  vpc_id      = aws_vpc.isolated_test[0].id
}

resource "aws_vpc_security_group_ingress_rule" "endpoint_https" {
  count = local.isolated_test ? 1 : 0

  security_group_id            = aws_security_group.endpoints[0].id
  referenced_security_group_id = aws_security_group.task.id
  ip_protocol                  = "tcp"
  from_port                    = 443
  to_port                      = 443
}

resource "aws_vpc_endpoint" "interface" {
  for_each = local.isolated_test ? toset(["ecr.api", "ecr.dkr", "logs"]) : toset([])

  vpc_id              = aws_vpc.isolated_test[0].id
  service_name        = "com.amazonaws.${var.region}.${each.key}"
  vpc_endpoint_type   = "Interface"
  private_dns_enabled = true
  subnet_ids          = [aws_subnet.isolated_test[0].id]
  security_group_ids  = [aws_security_group.endpoints[0].id]
  tags                = { Name = "doc-provenance-${each.key}" }
}

resource "aws_vpc_endpoint" "s3" {
  count = local.isolated_test ? 1 : 0

  vpc_id            = aws_vpc.isolated_test[0].id
  service_name      = "com.amazonaws.${var.region}.s3"
  vpc_endpoint_type = "Gateway"
  route_table_ids   = [aws_route_table.isolated_test[0].id]
  tags              = { Name = "doc-provenance-s3" }
}
