resource "clickhousedbops_user" "service" {
  cluster_name                    = "cluster"
  name                            = "service"
  password_sha256_hash_wo         = sha256("changeme")
  password_sha256_hash_wo_version = 1
}

# Limit a service account per hour and per day, and track its weekly consumption.
resource "clickhousedbops_quota" "service" {
  cluster_name = "cluster"
  name         = "service_quota"
  keyed_by     = "user_name"

  intervals = {
    "1 hour" = {
      max_queries   = 1000
      max_read_rows = 1000000000
    }
    "1 day" = {
      randomized         = true
      max_queries        = 10000
      max_read_rows      = 10000000000
      max_execution_time = 3600
    }
    # An interval without limits only tracks consumption.
    "1 week" = {}
  }

  grantee_names = [clickhousedbops_user.service.name]
}

# Track the consumption of everyone except the service account, without limits.
resource "clickhousedbops_quota" "tracking" {
  cluster_name = "cluster"
  name         = "tracking"

  intervals = {
    "1 day" = {}
  }

  grantee_all_except = [clickhousedbops_user.service.name]
}
