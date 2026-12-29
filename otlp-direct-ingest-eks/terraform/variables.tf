variable "region" {
  type    = string
  default = "us-east-1"
}

variable "cluster_name" {
  type    = string
  default = "otlp-direct-eks"
}

variable "eks_version" {
  type    = string
  default = "1.36" # Makefile passes the region default version via -var
}

variable "vpc_cidr" {
  type    = string
  default = "10.52.0.0/16"
}

variable "node_instance_type" {
  type    = string
  default = "t4g.medium"
}

variable "node_desired_size" {
  type    = number
  default = 2
}

variable "owner" {
  description = "Value for the Owner tag on every AWS resource (e.g. your email)."
  type        = string
  default     = "otlp-direct-ingest-lab"
}
