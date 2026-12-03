"""One extra GET for an adapter that has no existing listing retry."""

import time

import requests


_RETRYABLE_STATUS = {408, 425, 500, 502, 503, 504}
_DELAY_SECONDS = 2


class BoundedGetRetry:
    """Share one retry across a source and preserve all response validation."""

    def __init__(self, session):
        self.session = session
        self.used = False

    def get(self, url, **kwargs):
        if self.used or getattr(type(self.session), "manages_transport_retries", False):
            return self.session.get(url, **kwargs)
        try:
            response = self.session.get(url, **kwargs)
        except (requests.ConnectTimeout, requests.ReadTimeout):
            pass
        else:
            headers = getattr(response, "headers", {})
            final_url = getattr(response, "url", None) or url
            # Surface provider holds and deterministic client errors immediately.
            if (
                response.status_code not in _RETRYABLE_STATUS
                or "Retry-After" in headers
                or "retry-after" in headers
                or getattr(response, "history", ())
                or final_url.partition("?")[0] != url.partition("?")[0]
            ):
                return response
            close = getattr(response, "close", None)
            if callable(close):
                close()

        self.used = True
        time.sleep(_DELAY_SECONDS)
        return self.session.get(url, **kwargs)
