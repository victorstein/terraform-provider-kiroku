resource "kiroku_project_key" "tempura" {
  project_id = kiroku_project.tempura.id
}

output "tempura_dsn" {
  value     = kiroku_project_key.tempura.dsn
  sensitive = true
}
