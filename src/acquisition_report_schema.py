"""Field names for the public acquisition summary, shared with the CI wrapper."""

ACQUISITION_VERSION = 1
ACQUISITION_IDENTITY_VERSION = 2
WORKDAY_RECOVERY_COUNTS = (
    "identity_unavailable", "identity_eligible", "admitted", "overflow", "admitted_contacted",
)
DEFERRAL_DISPOSITIONS = (
    "recovery_overflow", "stored_cooldown", "request_admission_backpressure", "provider_hold",
    "other_internal_deferral",
)
DISPOSITIONS = (
    *DEFERRAL_DISPOSITIONS, "http_response", "provider_failure", "transport_failure", "unknown_failure_stage",
)
SOURCE_COUNTS = (
    "configured", "represented", "selected", "adapter_invoked", "enumeration_completed",
    "enumeration_confirmed", "enumeration_unavailable", "authoritative_complete", "internally_deferred", *DISPOSITIONS,
)
POST_COUNTS = ("sources", "requests", "http_responses", "http_429", "provider_failures",
               "transport_failures", "unresolved")
