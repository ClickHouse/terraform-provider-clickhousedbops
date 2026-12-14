resource "clickhousedbops_role" "analyst" {
  cluster_name = var.cluster_name
  name         = "${var.name_prefix}analyst"
}

# The test creates the events table, since the provider doesn't manage tables.
resource "clickhousedbops_masking_policy" "events_pii" {
  name          = "${var.name_prefix}events_pii"
  database_name = "${var.name_prefix}logs"
  table_name    = "events"

  masks = {
    "email" = "'** redacted **'"
    "ip"    = "concat(splitByChar('.', ip)[1], '.x.x.x')"
  }

  where_expression = "owner != 'internal'"

  grantee_names = [clickhousedbops_role.analyst.name]
}

resource "clickhousedbops_masking_policy" "events_ip" {
  name          = "${var.name_prefix}events_ip"
  database_name = "${var.name_prefix}logs"
  table_name    = "events"
  priority      = 1

  masks = {
    "ip" = "'** redacted **'"
  }

  grantee_all_except = [clickhousedbops_role.analyst.name]
}
