"""One extra GET for an adapter that has no existing listing retry."""

import time

import requests

from src.scraper.company_careers.adapters import provider_hold


_RETRYABLE_STATUS = {408, 425, 500, 502, 503, 504}
_DELAY_SECONDS = 2


class BoundedGetRetry:
    """Share one retry across a source and preserve all response validation."""

    def __init__(self, session):
        self.session = session
        self.used = False

    def get_once(self, url, **kwargs):
        return self.session.get(url, **kwargs)

    def get(self, url, **kwargs):
        if self.used or getattr(type(self.session), "manages_transport_retries", False):
            return self.get_once(url, **kwargs)
        try:
            response = self.get_once(url, **kwargs)
        except (requests.ConnectTimeout, requests.ReadTimeout):
            pass
        else:
            final_url = getattr(response, "url", None) or url
            # Surface provider holds and deterministic client errors immediately.
            if (
                response.status_code not in _RETRYABLE_STATUS
                or provider_hold(response)
                or getattr(response, "history", ())
                or final_url.partition("?")[0] != url.partition("?")[0]
            ):
                return response
            close = getattr(response, "close", None)
            if callable(close):
                close()

        self.used = True
        time.sleep(_DELAY_SECONDS)
        return self.get_once(url, **kwargs)
