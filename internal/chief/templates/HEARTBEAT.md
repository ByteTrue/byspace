# Heartbeat Tasks

<!--
This file is checked periodically by the BySpace daemon. While the Chief heartbeat scheduler is enabled, it reads this file on its interval (30 minutes by default) and skips the run when there are no tasks.

Use this file for background checks with flexible timing that should stay quiet unless there is something useful to report. For a specified time or interval, including recurring reminders such as "every day at 8am", use `byspace chief cron` instead. Heartbeat does not guarantee that schedule. Regular cron jobs normally deliver each run's result back to their saved chat/session.

If this file has no tasks (only headers and comments), the agent will skip it. Completed tasks should be deleted, not kept - heartbeat only reads "Active Tasks".
-->

## Active Tasks

<!-- Add your periodic tasks below this line -->
