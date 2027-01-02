# Database migrations

The executable migrations are embedded in the gateway binary from
`internal/store/migrations`. Keeping the canonical SQL beside the Go package
allows `go:embed` to include it without filesystem traversal.

Current migrations:

- `internal/store/migrations/0001_initial.sql` — PostgreSQL 17 initial schema.
- `internal/store/migrations/0002_billing.sql` — billing accounts, subscriptions,
  reservations, and immutable ledger entries.
- `internal/store/migrations/0003_password_credentials.sql` — Argon2id password
  credentials and recovery support.
- `internal/store/migrations/0004_subscription_period_limits.sql` — finite
  subscription period limits.
- `internal/store/migrations/0005_official_token_pricing.sql` — versioned pricing
  snapshots and ledger metadata.
- `internal/store/migrations/0006_api_key_lifecycle.sql` — encrypted API Key
  secrets, active credential lifecycle, and non-secret historical references.
- `internal/store/migrations/0007_upstream_accounts.sql` — upstream account
  metadata and historical usage attribution.
- `internal/store/migrations/0008_model_access.sql` — model permissions and
  registration defaults.
- `internal/store/migrations/0009_upstream_allocation.sql` — account allocation
  weights and admission bindings.
- `internal/store/migrations/0010_billing_source_preferences.sql` — persistent
  user preferences to disable subscription and cash sources for new requests.
- `internal/store/migrations/0015_degraded_usage_state.sql` — permits terminal
  usage requests marked `degraded` when the upstream selected a different model.
- `internal/store/migrations/0031_group_period_limits.sql` — finite or unlimited
  group cycles; existing groups retain their saved period and usage as cycle 1/1.
- `internal/store/migrations/0034_multi_subscriptions.sql` — independent
  subscriptions, purchased entitlement segments, explicit model scopes,
  personal spending priorities and versioned admission-time funding snapshots.
  Detaches legacy plans once; requires model initialization after catalog sync
  and before serving. See the multi-subscription upgrade procedure in
  `docs/operations.md`.
- `internal/store/migrations/0035_cpa_v8_0_30_model_catalog.sql` — one-time CPA
  v8.0.30 catalog cutover. Retains five removed model IDs as inactive history,
  activates `claude-haiku-5-5` and `gemini-4-argon-high`, snapshots
  defaults/user permissions/multipliers,
  and leaves keys, balances, usage, ledger rows, and admission snapshots
  untouched. Conditional rollback is in `scripts/rollback-cpa-model-config.sql`.
- `internal/store/migrations/0036_billing_model_scopes.sql` — adds the Owner's
  global cash model scope and per-group model scopes. Existing scopes are
  initialized from the current manageable catalog at gateway startup.
- `internal/store/migrations/0038_cpa_v8_0_48_model_catalog.sql` — one-time CPA
  v8.0.48 catalog cutover. Retains `gpt-5.5`, which upstream removed from every
  Codex catalog, as inactive history; adds no model. Snapshots defaults/user
  permissions/multipliers and leaves keys, balances, usage, ledger rows,
  subscription scopes, and admission snapshots untouched. The conditional
  rollback in `scripts/rollback-cpa-model-config.sql` applies only the newest
  cutover table present.
- `internal/store/migrations/0040_site_settings.sql` — Owner-edited community
  (QQ group) and manual recharge instructions, plus fixed-slot PNG/JPEG images
  re-encoded by the gateway. Both sections start disabled. No payment is
  verified or credited by this table.
- `internal/store/migrations/0041_upstream_account_alias.sql` — Owner-chosen
  upstream account aliases shown beside the synchronized name or masked email.
  Empty for existing accounts; synchronization never overwrites them, and the
  constraint rejects `@` so a full email cannot be stored as an alias.
- `internal/store/migrations/0042_group_account_usage_visibility.sql` — Owner
  opt-in per group that lets members read the five-hour and weekly usage of
  the accounts in the group's selected Codex and Claude pools. Every existing
  group starts disabled; "all accounts" pools never expose accounts.
- `internal/store/migrations/0043_billing_reservation_layers.sql` — funding
  rule 4: admission snapshots every usable funding source as an ordered layer
  (groups by priority, then personal) with its account pool, and settlement
  charges the first layer whose pool contains the account that served the
  request. Rules 1-3 settle unchanged.
- `internal/store/migrations/0044_upstream_quota_guard.sql` — Gateway-owned
  quota guard: a global safety percentage (default 5) and, per Codex or Claude
  account, the last five-hour and weekly reading, the limited state with its
  restore time (reset + 5 minutes) and the automatic check schedule. Accounts
  start without a row and are therefore available.
- `internal/store/migrations/0045_ss2022_egress_cipher.sql` — widens the
  account egress node cipher check to accept `2022-blake3-aes-128-gcm`.
  Existing nodes are unchanged. Gateway and `account-egress` validate the
  Base64 pre-shared key format before a node reaches Mihomo.
- `internal/store/migrations/0046_user_model_routes.sql` — per-user model
  routes. A request for `source_model` is admitted, priced, funded and
  forwarded as `target_model`; `usage_requests.requested_model` keeps the
  client's model. Existing rows are unchanged.
- `internal/store/migrations/0047_protocol_conversion_settings.sql` — Owner
  switch for protocol conversion, off by default. While off, `claude-*` models
  are accepted only on native `/v1/messages`; Claude through OpenAI Responses
  (including model routes to a Claude target) is rejected before admission.
- `internal/store/migrations/0048_socks5_egress.sql` — account egress nodes
  gain `protocol` (`ss` or `socks5`) and `username`. A SOCKS5 node has no
  cipher and either no authentication (empty username, no password) or a
  username with an encrypted password. Existing nodes stay `ss` and are
  unchanged.
- `internal/store/migrations/0049_model_family_scopes.sql` — billing model
  scopes (subscriptions, entitlements, plans, groups, cash) may name a whole
  family (`family:gpt`, `family:gemini`, `family:claude`), which also covers
  models priced later. One-time conversion: a row whose scope already names
  every active model of a family, in the catalog the previous binary
  synchronized, gains that family's token and keeps its exact models. Converted
  plans get a new version, converted subscriptions a new configuration version;
  plan snapshots and ledger rows are unchanged. One
  `billing.model_families_converted` audit event records the counts.

- `internal/store/migrations/0050_model_suppliers.sql` — API Key model
  suppliers. `upstream_accounts.credential_kind` distinguishes OAuth accounts
  from suppliers; `model_suppliers` stores the encrypted key, Base URL and
  accepted models. Existing accounts stay `oauth`.
- `internal/store/migrations/0051_tenant_upstream_ownership.sql` — upstream
  account ownership for the aggregation gateway. `owner_user_id` NULL is a
  platform account (every existing account); a tenant account can never join a
  group pool, an exclusive grant or a per-user account scope (enforced by
  triggers), and its owner is set once. Adds `admin_suspended`,
  `egress_registrations.tenant_user_id` and the `marketplace_settings`
  singleton, disabled by default. Platform selection paths ignore tenant
  accounts; while the marketplace is enabled, accounts unknown to the Gateway
  are not eligible.
- `internal/store/migrations/0052_tenant_provider_lifecycle.sql` — tenant
  providers (aggregation gateway stage 2). `credential_removed_at` marks an
  account whose credential was deleted: it is released, no funding path uses
  it, and the next login of it claims it (suppliers deleted earlier are
  backfilled). Ownership is no longer write-once: the replaced
  `guard_upstream_account_owner` trigger accepts a change only when the
  transaction names it a `claim` or an Owner `transfer`, still keeps tenant
  accounts out of platform-only structures, and refuses an owner whose egress
  node differs. `egress_servers.owner_user_id` lets tenants run their own
  nodes (immutable); triggers bind accounts and registrations only to nodes of
  the same owner. Adds `marketplace_settings.max_egress_servers_per_user`
  (default 5).
- `internal/store/migrations/0053_plan_provider_scopes.sql` — plan provider
  scopes, funding rule 5 and self-use (aggregation gateway stage 3).
  `billing_plans.seller_user_id` (immutable; NULL is a platform plan),
  `billing_plan_provider_scopes` (`all`/`selected`, every existing plan
  `all`) and `billing_plan_provider_accounts` (a trigger accepts only
  accounts of the plan's seller that still hold a credential).
  `billing_subscriptions.source_plan_id` is the plan a subscription was bought
  from, backfilled from `plan_id` and immutable. `billing_accounts.
  self_use_enabled` (default true). Reservations accept funding rule 5 and a
  layered reservation without personal sources; a rule 5 settlement may record
  a positive cost with nothing charged and nothing uncovered, which is exactly
  a request served by the user's own account (self-use). `billing_reservation_layers` gains `kind`
  (`group`, `subscription`, `self`, `personal`; existing rows backfilled) and
  the bound subscription period of a restricted subscription layer.
- `internal/store/migrations/0054_marketplace.sql` — seller plans, review and
  the plan marketplace (aggregation gateway stage 4). `billing_plans` gains
  `review_status` (`draft`/`pending`/`approved`/`rejected`; every existing
  plan is approved, and a check keeps platform plans approved and never
  suspended), `review_note`, `reviewed_by_user_id`, `reviewed_at`,
  `submitted_at`, `description` and `admin_suspended` (Owner takedown).
  `marketplace_sales` records every seller plan sale or renewal once per
  operation: gross, the commission rate in force, commission (rounded down to
  12 decimals), the seller's net, the per-seller `buyer_number` the seller sees
  instead of the buyer, and both ledger entries (cleared, not blocking, when
  information cleanup removes them). The ledger accepts `plan_sale_income`,
  the seller's credit, which also opens a cash lot.
- `internal/store/migrations/0055_tenant_user_deletion.sql` — permanently
  deleting a member who once held tenant resources (aggregation gateway stage
  5). `upstream_accounts.owner_deleted_at` marks a released account whose
  owner was deleted: it has no owner, serves nobody and is in nobody's
  management scope, the platform's included, until a login claims it (a
  check keeps the marker on released, ownerless rows only). The replaced
  `guard_upstream_account_owner` trigger additionally accepts the
  `owner_deleted` reason, only for a released account that becomes ownerless
  and marked. Adds an index on `marketplace_sales(buyer_user_id)` for the
  deletion blockers. Information cleanup now also removes a sale older than
  the cutoff once both of its ledger entries are gone.
- `internal/store/migrations/0056_third_party_consent.sql` — the buyer's
  consent to member-run API key suppliers belongs to the subscription
  (aggregation gateway stage 5). `billing_subscriptions.
  third_party_acknowledged_at` is set by a purchase or renewal that
  acknowledges third-party suppliers and by the buyer's own consent route,
  and cleared when the buyer withdraws it. Without it, a seller plan's
  subscription is served only by the seller's OAuth accounts, even after the
  seller adds an API key supplier to the plan's scope. Existing subscriptions
  start without consent (fail closed).

- `internal/store/migrations/0057_mihomo_outbounds.sql` adds HTTP CONNECT, its TLS server name and the remaining remote Mihomo adapters. Advanced nodes keep their protocol-specific parameters in the encrypted credential column. Mesh nodes use peer discovery instead of a host and port. Existing SS and SOCKS5 rows retain their constraints and bindings.
- `internal/store/migrations/0058_credential_registration_result.sql` adds `egress_registrations.already_present` so a replay returns the original ownership claim result.
- `internal/store/migrations/0058_egress_domain_allowlist.sql` adds `egress_allowed_domains`, the Owner-managed host names (exact or `*.` subdomain wildcard, every port) that member egress servers may use instead of a public IPv4 literal.
- `internal/store/migrations/0059_billing_channels.sql` seeds the default billing channel with all three model families enabled at `1.0×` and binds existing official plans to it. Member plans retain a null channel. Existing reservations start with an empty channel snapshot and settle at their original rate.
- `internal/store/migrations/0060_custom_plan_amounts.sql` adds amount thresholds and allowance multipliers to platform plans. Marketplace sales record the purchased quantity, with historical sales counting as one subscription each. Reservations can track each purchased period separately when multiple subscriptions share a forwarding candidate.
- `internal/store/migrations/0061_official_discount.sql` adds the singleton `official_discount_settings` row (disabled, ratio `1`, revision 1). The Owner's ratio (`0 < ratio ≤ 1`, at most six decimals) discounts only official plan purchases and renewals while enabled and below 1; member plans and historical ledger rows are unchanged. It also allows the global `official_discount` billing operation and ledger entry type.
- `internal/store/migrations/0062_plan_purchase_limits.sql` adds `billing_plan_purchase_limits`: each plan's purchase limit (`0` = no limit, at most 1,000,000) and the number of subscriptions bought since `counted_since`. Existing plans have no row, which reads as no limit with nothing counted, so purchases before the upgrade do not count. At this migration, renewals did not count. The plan's merchant (the Owner for official plans, the seller for member plans) may reset the count to 0.
- `internal/store/migrations/0063_seller_buyer_names.sql` adds `marketplace_settings.sellers_see_buyer_names` (default `false`). While the Owner turns it on, sellers see the display names of the buyers of their own plans in their sales and sold subscriptions; otherwise they see only the per-seller buyer number.

- `internal/store/migrations/0064_negative_balance_and_refunds.sql` permits signed account/ledger balances and tracks cash overdrafts. It snapshots historical purchase and renewal amounts where they can be recovered exactly, and records subscription refunds and seller income reversals.
- `internal/store/migrations/0066_member_plan_period_limits.sql` sets member plan minimums to one and bumps the affected catalog versions. The constraint applies only to member plans. Listing, review, paid entitlements, transaction history and existing counters are preserved. New member renewals count against the existing limit.
- `internal/store/migrations/0067_marketplace_seller_trust.sql` adds the Owner-controlled `users.marketplace_trusted` flag. Trusted members' new plan submissions and substantive plan updates bypass manual review. Existing pending plans remain pending.
- `internal/store/migrations/0068_upstream_concurrency_defaults.sql` changes the default concurrent limit for new upstream account rows to 3. Existing account limits are unchanged; API key supplier creation writes its own default of 10000.
- `internal/store/migrations/0070_alpha_search.sql` registers `alpha.search` for usage detail and rollups. It seeds the per-request price at zero, adds the audited Owner setting and allows fixed-price reservations and ledger snapshots.
- `internal/store/migrations/0071_supplier_feature_rules.sql` stores feature routing rules per API key supplier. Existing suppliers start unrestricted.
- `internal/store/migrations/0072_usage_feature_routing.sql` adds feature identifiers and a routing reason to usage records. Both are empty for historical requests.
- `internal/store/migrations/0073_gateway_settings.sql` stores the Owner's global API request switch. Requests start enabled at revision 1. Changes persist across restarts.
- `internal/store/migrations/0074_original_cost.sql` records the original price on new usage ledger entries. The reporting function reads historical prices from snapshots without rewriting ledger rows. Account allocation uses this same price before model and channel multipliers.
- `internal/store/migrations/0075_billing_plan_display_order.sql` adds a shared display order for platform and marketplace plans. Existing plans keep their creation order, and new plans receive an order after existing plans.
- `internal/store/migrations/0076_remove_device_dimension_and_allow_permanent_api_keys.sql` removes managed devices and their stored attribution from API keys and historical usage. API keys can have no expiry, represented by a null `expires_at`.
- `internal/store/migrations/0077_app_authorizations.sql` adds a unique per-user application ID for authorized API keys. The new `one_time_codes` table stores purpose-bound digests and resource references. Removing an app key also removes its codes.
- `internal/store/migrations/0078_images.sql` adds `images.generations` and `images.edits` to usage details and rollups. The two endpoints share an audited price setting, initially USD 0.05 per successful request. Each reservation and ledger entry snapshots that price independently of Alpha Search.
- `internal/store/migrations/0079_subscription_covers.sql` adds a cover level to billing plans. All existing plans remain in the ordinary catalog at level 0. Platform plans with levels 1 through 6 appear as official subscriptions, ordered by level and then display order. Member plans always use 0. This does not change pricing, discounts, or previously purchased rights.
- `internal/store/migrations/0080_supplier_combinations.sql` adds OAuth routing rules and combination attribution. Physical accounts retain their usage.
- `internal/store/migrations/0081_supplier_combination_access.sql` adds logical accounts, enforces member access restrictions and indexes allocation costs.
- `internal/store/migrations/0082_supplier_responses_websocket.sql` adds an opt-in for native Responses WebSocket on each API key supplier. Existing and new suppliers default to off.
- `internal/store/migrations/0083_gateway_runtime_settings.sql` stores the Owner’s runtime overrides for concurrency, Connect, Gemini and Responses WebSocket. Each group starts at revision 1 and inherits its deployment defaults. The existing global API switch is unchanged.
- `internal/store/migrations/0084_api_key_channels.sql` binds existing API keys to the previous default channel with member access enabled, removes plan bindings, initializes model grants and adds provider restrictions. The Owner can change the default for new keys, new models and keyless platform funding. Existing keys and reservations retain their assignments.
- `internal/store/migrations/0085_billing_channel_members.sql` adds channel visibility, member grants, new-key defaults and per-family public channel multiplier overrides. Existing channels stay public. No keys or billing snapshots are rewritten.
- `internal/store/migrations/0086_gemini_supplier_models.sql` stores Gemini upstream model names by supplier and request format. Existing suppliers retain their exact model names and format defaults.
- `internal/store/migrations/0087_retention_policies.sql` splits automatic retention into runtime (30 days), settled consumption (60 days), summaries (180 days) and finance (180 days). All four are enabled at the next 04:00 Asia/Shanghai. Existing jobs retain their confirmed scope.
- `internal/store/migrations/0088_retention_usage.sql` adds daily usage totals for accounts and sellers. The cleanup worker writes them atomically with charge removal. Previously purged history cannot be recovered.
- `internal/store/migrations/0089_registration_notices.sql` records the notice version, documents, acknowledgements, method and time atomically with each new account. It does not backfill consent. Deleting the user, including rejection of a pending application, removes its receipt.
- `internal/store/migrations/0090_redemption_cards.sql` adds immutable batch terms, per-copy delivery and prepaid allocations, one-time code digests, user cards, operation identities and single-use receipts. Existing balances and subscriptions are unchanged.
- `internal/store/migrations/0091_card_rates.sql` adds time-limited channel rate grants by user and model family. Existing channel multipliers, personal settings and in-flight funding snapshots remain valid.
- `internal/store/migrations/0092_card_draw_pools.sql` adds versioned prize pools and dedicated inventory for optional wallet draws. No pool is published by default.
- `internal/store/migrations/0093_card_draw_orders.sql` records draw debits, immutable results and issuance receipts for retries and history.
- `internal/store/migrations/0094_card_wallet.sql` hides deleted expired cards from the wallet and links individual use receipts to their batch operation.
- `internal/store/migrations/0095_chat_completions.sql` allows `chat.completions` in usage requests and daily and monthly summaries. Both Chat paths use existing OpenAI token prices.
- `internal/store/migrations/0096_upstream_account_retention.sql` retires deleted OAuth accounts and API key suppliers, and revokes their grants and egress registrations. After the upgrade, maintenance batches purge unused records even with automatic retention off. Future deletions purge metadata immediately if no attributed usage, charges or archived summaries remain. Only the opaque retired ID survives to prevent reuse.
- `internal/store/migrations/0097_api_key_usage_access.sql` adds `api_keys.allow_account_usage`. Existing and new keys, including Connect grants, default to account-wide balance and aggregate usage access. Users can turn it off per key without changing inference permissions.

Run migrations through `store.Migrate`; do not execute copied, out-of-band SQL.
The runner verifies the SHA-256 checksum of every migration that has already
been applied.
