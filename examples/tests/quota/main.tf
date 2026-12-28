resource "clickhousedbops_role" "reader" {
  cluster_name = var.cluster_name
  name         = "quota_reader"
}

resource "clickhousedbops_user" "service" {
  cluster_name                    = var.cluster_name
  name                            = "quota_service"
  password_sha256_hash_wo         = sha256("test")
  password_sha256_hash_wo_version = 1
}

resource "clickhousedbops_quota" "service" {
  cluster_name = var.cluster_name
  name         = "service_quota"
  keyed_by     = "user_name"

  intervals = {
    "1 hour" = {
      max_queries        = 1000
      max_read_rows      = 1000000000
      max_execution_time = 1.001
    }
    "1 day" = {
      randomized  = true
      max_queries = 10000
    }
    "1 week" = {}
  }

  grantee_names = [clickhousedbops_user.service.name, clickhousedbops_role.reader.name]
}

resource "clickhousedbops_quota" "all_except_service" {
  cluster_name = var.cluster_name
  name         = "all_except_service"

  # The quota applies to everyone else, including the user Terraform connects as, so it only tracks consumption.
  intervals = {
    "90 minutes" = {}
  }

  grantee_all_except = [clickhousedbops_user.service.name]
}

# An empty grantee_all_except set applies the quota to everyone, with no exclusions.
resource "clickhousedbops_quota" "all_users" {
  cluster_name = var.cluster_name
  name         = "all_users"

  intervals = {
    "1 day" = {}
  }

  grantee_all_except = []
}
