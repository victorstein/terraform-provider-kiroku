resource "kiroku_monitor" "publish_update" {
  project_id = kiroku_project.tempura.id
  slug       = "publish-update"
  name       = "Publish update"
  schedule = {
    crontab = "0 * * * *"
  }
  timezone = "America/Managua"
}
