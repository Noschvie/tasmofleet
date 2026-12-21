---
section: Added
user: With more than one location, the dashboard shows the status of each.
---
A tile per location says OK, Warning, Critical or Unknown and counts why, and opens the device list of that location. Critical means that a production device has been offline for 5 minutes or longer; a restart or an update TasmoFleet runs raises nothing. Warnings are values that differ from the location or the policy, a newer firmware release, a failed backup, stale values and a refused login. Development and lab devices are counted but never change the status (#1343, thanks @Noschvie)
