## release/v0.13.0 — a user's timezone is empty until they choose one

- `UserSettings.timezone` is empty for a user who has not chosen a timezone,
  where it was `UTC`; the console then shows times in the browser's.
  `UpdateMine` takes an empty timezone, which returns the user to that.
- Migration `171` empties every stored `UTC`, which was also written for users
  who had only saved something else and cannot be told from a choice. A user
  who wants `UTC` chooses it again on the profile page.
