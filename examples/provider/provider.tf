terraform {
  required_providers {
    kiroku = {
      source = "victorstein/kiroku"
    }
  }
}

# token falls back to KIROKU_TOKEN, and url to KIROKU_URL, then https://kiroku.hanabi-labs.com.
provider "kiroku" {}
