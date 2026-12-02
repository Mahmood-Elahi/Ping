# Posting age and discovery

Ping previously used `first_seen_at` as a fallback for employer posting age. The New Jobs tab also used discovery alone. In the staged Supabase path, an existing job's stored age bands could remain at their insertion values while the finalizer advanced the observation, and the Sheets query displayed those historical labels. Ranking gave a recency bonus for the normalized `updated_at` value, which can contain an edit timestamp.

The revised path calculates posting age from employer evidence at reconciliation and again when reading jobs for Sheets. No date produces a null storage band and **Posting Date Unknown** in Sheets. The New Jobs tab shows **Newly Posted** and **Recently Discovered** as independent facts and exposes both dates when available.

## Source and identity behavior

- SmartRecruiters `releasedDate`, Workable `published_on`, BambooHR `datePosted`, ClearCompany `postedDate`, ADP `postDate` and `postingDate`, and iCIMS listing dates now travel via explicit posting metadata. Ashby list variants, Deel and JSON-LD JobPosting extractors, and the Dyson, Shazamme and Aurora endpoints forward their explicit posting or publication dates.
- Greenhouse edit dates and Phenom update-date fallbacks do not count as posting dates. Greenhouse `first_published` and Phenom `postedDate` can supply a posting date. Lever's undocumented `createdAt` is no longer promoted to posting age. Previously persisted Lever dates without verified provenance are hidden from posting age.
- The Workday `30+ days ago` label provides a lower bound. Ping withholds a calendar date when that is its only evidence and uses discovery to enforce the storage age limit. Timezone-aware timestamps normalize to UTC. Date-only evidence keeps calendar precision.
- An earlier verified date can correct a legacy date without provenance. Stronger evidence can replace an estimate or refine a date within the same day. Conflicting observations leave a previously verified absolute date intact. Stable provider IDs preserve discovery through URL changes. A later date for the same ID needs explicit repost evidence, including a new Ashby publication after confirmed closure. A distinct provider posting ID keeps separate discovery history. URL-only identities can still change when a provider changes the actual path and supplies no stable alternate identity.

## Offline scenarios

The existing SmartRecruiters contract fixture supplies a release time of August 10. Replaying it when first discovered 30 days later changes **New** to **Stale / Recently Discovered**. The retained dashboard-style fixture with a stale stored **Fresh** label and no employer date now displays **Posting Date Unknown / Recently Discovered**. A posting verified today can display **New / Newly Posted / Recently Discovered**. The retained Actions logs contain coverage counts without individual job dates, and the available local jobs database was empty. These examples come from offline fixtures and carry no production-row attribution.

Ranking recency uses posting evidence. Deadlines keep priority in urgency and expiration, and an old posting gains no high-urgency boost merely because it was discovered today. Stale observations remain eligible for storage within the existing age cap and can appear briefly in New Jobs. The existing 60-day, confirmed closure and history cleanup limits continue to apply. The two-complete-absence rule and exact identity contracts remain in force.

The current schema supports this change. Posting-date provenance uses a small key in existing JSON metadata, and the existing source-scoped RPC writes verified dates. The staged RPC's historical cached age bands are recomputed at dashboard read time. No database migration or bulk backfill is required. The next authorized publication picks up recomputed bands immediately, with source-date corrections applied as sources are observed again.
