resource "kiroku_alert_rule" "issue_new" {
  project_id       = kiroku_project.tempura.id
  key              = "issue_new"
  kind             = "issue_new"
  enabled          = true
  throttle_minutes = 30
}

resource "kiroku_alert_rule" "fatal_event" {
  project_id       = kiroku_project.tempura.id
  key              = "fatal_event"
  kind             = "fatal_event"
  enabled          = true
  throttle_minutes = 5
}
