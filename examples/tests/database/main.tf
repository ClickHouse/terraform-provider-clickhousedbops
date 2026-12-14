resource "clickhousedbops_database" "logs" {
  cluster_name = var.cluster_name
  name         = "${var.name_prefix}logs"
  comment      = "Database for logs"
}
