resource "kiroku_uptime_check" "feed" {
  project_id       = kiroku_project.tempura.id
  slug             = "feed"
  name             = "Tempura feed"
  url              = "https://tempura.example.com/feed.json"
  json_field       = "data.items"
  interval_seconds = 120
}
