Manages a ClickHouse quota, which limits the resources users and roles consume over intervals of time.

Resource can be imported by `id` or name, prefixed with the cluster name on a multi node cluster: `<cluster name>:<id or name>`.

## Intervals

`intervals` is keyed by the interval duration, for example `"1 hour"`, `"90 minutes"` or `"2 days"`. ClickHouse keeps only the duration of an interval in seconds and the provider reads it back in the largest unit that divides it, so keys must be written that way, singular for 1 and plural otherwise: `"1 hour"`, not `"60 minutes"` or `"3600 seconds"`; `"1 week"`, not `"7 days"`. Other spellings are rejected with the expected form, so that a key doesn't show as changed after import. A month is 1/12 of a year and a year is 365.2425 days, so `"1 month"` is 2629746 seconds. The longest interval is 4294967295 seconds (about 136 years).

Interval windows are aligned to the Unix epoch, in UTC: an hourly window ends at the start of every hour and a daily one at midnight UTC. A weekly window ends on Thursday at midnight UTC, because 1 January 1970 was a Thursday. Months, quarters and years are blocks of their length in seconds counted from the epoch, not calendar months. Set `randomized = true` to start the window of every key at a random point instead.

An interval without limits only tracks consumption (`TRACKING ONLY`), which shows up in `system.quotas_usage`. Within an interval, a limit left out is not enforced, and ClickHouse also treats a limit of `0` as no limit.

## Changes

Every change is applied in place with `ALTER QUOTA`, except `cluster_name`, which recreates the quota. ClickHouse keeps the consumption counted so far, with these exceptions:

- Removing an interval, or changing its duration, discards its consumption: an interval with a new duration starts from zero.
- Consumption is counted per key value, so changing `keyed_by` starts counting from zero for the new keys.
- Toggling `randomized` keeps the windows that are already counted; only keys counted for the first time afterwards, or after a server restart, start their windows the new way.

## Grantees

Set exactly one of:

- `grantee_names`: a set of user and role names. ClickHouse stores these as one untyped list and resolves each name to a user before a role, so users and roles are not distinguished here.
- `grantee_all_except`: apply to all users and roles, excluding the ones listed. An empty set (`[]`) applies to everyone with no exclusions.

When a grantee is dropped, ClickHouse removes it from the quota, and recreating a user or role with the same name doesn't add it back. The next plan shows the grantee being added again. A quota changed outside Terraform to apply to nobody also shows as a change.

## ClickHouse versions

- `max_failed_sequential_authentications` requires ClickHouse 24.2, `keyed_by = "normalized_query_hash"` and `max_queries_per_normalized_hash` 26.4, and `max_written_rows` 26.10. Plan fails with an error when the server is older.
- Before 26.6, ClickHouse enforces only one of the quotas that apply to a user, directly, through a role or with `grantee_all_except`, and which one is not defined. Put all the intervals for a user in one quota, and keep other quotas, such as one for all users, from applying to that user.
- Before 26.10, changing `keyed_by` to `client_key` silently doesn't apply to a user who has already connected without a client key: ClickHouse keeps the previous key and limits for that user, also on new connections, and may stop applying other quota changes to connected users. Since 26.10, such a user's queries fail until the client supplies a key.
