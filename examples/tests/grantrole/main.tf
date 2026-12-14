resource "clickhousedbops_role" "reader" {
  cluster_name = var.cluster_name
  name         = "${var.name_prefix}reader"
}

resource "clickhousedbops_role" "writer" {
  cluster_name = var.cluster_name
  name         = "${var.name_prefix}writer"
}

resource "clickhousedbops_grant_role" "role_to_role" {
  cluster_name      = var.cluster_name
  role_name         = clickhousedbops_role.reader.name
  grantee_role_name = clickhousedbops_role.writer.name
  admin_option      = true
}

resource "clickhousedbops_user" "user" {
  cluster_name = var.cluster_name
  name         = "${var.name_prefix}user"

  auth {
    sha256_hash {
      value_wo         = sha256("test")
      value_wo_version = 1
    }
  }
}

resource "clickhousedbops_grant_role" "role_to_user" {
  cluster_name      = var.cluster_name
  role_name         = clickhousedbops_role.reader.name
  grantee_user_name = clickhousedbops_user.user.name
}
