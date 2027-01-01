Our job scheduler stores schedules as Quartz cron expressions (the `CronExpression` format of the Quartz Scheduler: seconds field first, optional year, `?`, `L`, `W`, `#`). The current `cron.py` is a quick unix-cron hack and computes wrong times for many real schedules (month-end billing, payroll on the nearest weekday, "third Friday" reports...). Payroll and billing depend on this, so it must be exact.

Make `next_fire(expr, after)` in `cron.py` fully compatible with Quartz `CronExpression`:

- returns the first fire time strictly after the naive `datetime` `after` (second resolution), or `None` if the schedule never fires again before the year 2100;
- raises `ValueError` for any expression Quartz would reject.

Add tests.
