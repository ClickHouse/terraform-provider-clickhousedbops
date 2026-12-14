resource "clickhousedbops_role" "reader" {
  cluster_name = var.cluster_name
  name         = "${var.name_prefix}reader"
}

resource "clickhousedbops_user" "john" {
  cluster_name = var.cluster_name
  name         = "${var.name_prefix}john"

  auth {
    sha256_hash {
      value_wo         = sha256("test")
      value_wo_version = 1
    }
  }
}

resource "clickhousedbops_row_policy" "permissive_to_role" {
  cluster_name  = var.cluster_name
  name          = "${var.name_prefix}reader_rows"
  database_name = "default"
  table_name    = "tbl1"
  select_filter = "1 = 1"
  grantee_names = [clickhousedbops_role.reader.name]
}

resource "clickhousedbops_row_policy" "restrictive_to_user" {
  cluster_name   = var.cluster_name
  name           = "${var.name_prefix}john_rows"
  database_name  = "default"
  table_name     = "tbl1"
  select_filter  = "owner_id = 'john'"
  is_restrictive = true
  grantee_names  = [clickhousedbops_user.john.name]
}

resource "clickhousedbops_row_policy" "permissive_to_all_except" {
  cluster_name       = var.cluster_name
  name               = "${var.name_prefix}all_except_rows"
  database_name      = "default"
  table_name         = "tbl1"
  select_filter      = "1 = 1"
  grantee_all_except = [clickhousedbops_user.john.name]
}

# An empty grantee_all_except set applies the policy to everyone, with no exclusions.
resource "clickhousedbops_row_policy" "permissive_to_all" {
  cluster_name       = var.cluster_name
  name               = "${var.name_prefix}all_rows"
  database_name      = "default"
  table_name         = "tbl1"
  select_filter      = "1 = 1"
  grantee_all_except = []
}
