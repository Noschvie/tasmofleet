---
section: Fixed
user: Home Assistant backups no longer miss TasmoFleet when it deletes an old file at the same moment
---
When TasmoFleet deleted a file (an old device backup, a firmware file, a database snapshot) while Home Assistant packed the app's data, Home Assistant left the whole app out of the backup and still reported the backup as completed. Deletes now wait until the app is packed (#1626)
