# This file is generated automatically please do not edit
terraform {
  required_providers {
    clickhousedbops = {
      version = "1.14.0"
      source  = "ClickHouse/clickhousedbops"
    }
  }
}

variable "clickhouse_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

provider "clickhousedbops" {
  host = "localhost"

  protocol = "native"
  port = 9000

  auth_config = {
    strategy = "password"
    username = "default"
    password = var.clickhouse_password
  }
}

# JWT authentication, e.g. against a ClickHouse Cloud service with a custom JWT provider.
# The user comes from the token, so username and password are not set.
# Requires the https or nativesecure protocol.
variable "clickhouse_jwt" {
  type      = string
  sensitive = true
  ephemeral = true
}

provider "clickhousedbops" {
  alias = "jwt"

  host = "abc123.us-east-1.aws.clickhouse.cloud"

  protocol = "https"
  port = 8443

  auth_config = {
    strategy = "jwt"
    # Alternatively, set the CLICKHOUSEDBOPS_JWT environment variable.
    jwt = var.clickhouse_jwt
  }
}
