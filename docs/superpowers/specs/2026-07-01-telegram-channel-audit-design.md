# Telegram Channel Audit Design

## Goal

Clean the Telegram account used by the old and new Jobstack deployments, then
establish a reviewed source set for the new collector. The audit changes only
channel subscriptions and, when necessary, creates an overflow `HR2` folder.
It must not otherwise reorganize folders while the old deployment runs.

## Target scope

Eligible vacancies cover non-technical roles in tech and digital:

- marketing, including brand, performance, growth, CRM, and SEO;
- content, editorial, community management, and social media;
- PR and communications;
- product management and product operations;
- project management, including broad Russian `руководитель проекта` roles;
- product, marketing, web, and business analytics;
- market, customer, and UX research.

Data science, data engineering, ML, analytics engineering, and other heavily
technical roles are outside scope. Mixed channels remain eligible when they
regularly serve the target audience. Chats and discussion groups are excluded;
only broadcast channels are eligible.

## Inputs and discovery

The audit starts from the account's current `HR` folder. It also checks every
user-supplied candidate by canonical Telegram identity rather than trusting a
possibly stale handle or description.

Before the audit, recover the active Telethon authorization without an
interactive login. The authoritative session is the old deployment's
`/home/user/.local/share/jobstack/telegram.session` on `server.local`; ignored
`preseed/` and `references/` data is not available in local Git. Create a
consistent SQLite backup while the old daemon remains online, transfer it and
the required Telegram API bootstrap values through a private path, and store
them outside the repository with owner-only permissions. Never print or commit
the authorization key or API secrets. Validate the copy using
`is_user_authorized()` and the expected account identity before reading folders;
if validation fails, stop rather than initiating login or sending an auth code.

Independent research must seek missing high-volume and high-signal sources in
every target domain. It must explicitly cover popular independent job channels
and official career channels for major Russian tech employers, including
Yandex, VK, MegaFon, Ozon, T-Bank, MTS, Beeline, Litres, and Bookmate. Other
major employers discovered during research are included in the same matrix.
Company coverage means verifying whether an active official vacancy channel
exists; it does not mean subscribing to a general corporate-news channel that
rarely publishes relevant jobs.

## Audit rules

For activity, inspect the latest ordinary channel post. Recommend removal when
there has been no ordinary post for 30 consecutive 24-hour periods. Ignore
service events; no assessment of whether posts are useful is made at this
stage.

For domain fit, inspect the latest 20 ordinary posts. Recommend removal or
rejection when they show no meaningful recurring coverage of the target scope.
Tech-heavy channels qualify only when relevant non-technical vacancies recur
often enough to justify collection. Borderline classifications remain visible
for human review rather than being changed automatically.

## Review output

Before any account mutation, produce one review table containing:

- channel name and canonical handle or stable Telegram identity;
- whether it is in `HR`, another folder, or not subscribed;
- last ordinary post date and approximate posting volume;
- assigned domain or future `common` classification;
- recommendation: keep, remove, add, or reject;
- concise evidence, confidence, and any ambiguity;
- proposed destination, `HR` or `HR2`.

The report also includes domain and company coverage summaries so omissions are
obvious. The user approves or edits the proposed changes before execution.

## Folder and execution policy

Do not modify any folder except `HR`, plus `HR2` if overflow requires it. Keep
the strongest and highest-volume eligible sources in `HR` to avoid disrupting
the old Jobstack. Put only overflow additions in `HR2`; do not rebalance merely
for neatness. Telegram's live folder capacity determines whether overflow is
needed.

After explicit approval, apply only the approved subscription and folder
changes. Re-read account state afterward and report successful changes,
failures, and any drift from the approved list.

## Safety and verification

The audit phase is read-only. Entity lookup failures, private or inaccessible
channels, renamed handles, and uncertain official status are reported rather
than guessed. Before execution, capture the affected folder membership so the
approved change set can be checked. After execution, verify subscriptions and
`HR`/`HR2` membership against that change set.

This channel audit precedes design and implementation of Telegram fetching,
SQLite storage, and subscription synchronization modules.
