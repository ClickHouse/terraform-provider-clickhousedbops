variable "protocol" {
  type    = string
  default = "native"
}

variable "host" {
  type    = string
  default = "localhost"
}

variable "port" {
  type    = number
  default = 9000
}

variable "auth_strategy" {
  type    = string
  default = "password"
}

variable "username" {
  type    = string
  default = null
}

variable "password" {
  type    = string
  default = null
}

variable "cluster_name" {
  type    = string
  default = null
}

variable "name_prefix" {
  type    = string
  default = ""
}

variable "cloud" {
  type    = bool
  default = false
}
