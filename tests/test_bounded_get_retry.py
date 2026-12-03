from types import SimpleNamespace
from unittest.mock import Mock

import pytest
import requests

from src.scraper.company_careers import bounded_get_retry


@pytest.mark.parametrize("status,headers", [
    (403, {}), (404, {}), (410, {}), (429, {}), (503, {"Retry-After": "60"}),
])
def test_deterministic_errors_and_provider_holds_get_no_extra_request(status, headers, monkeypatch):
    pause = Mock()
    monkeypatch.setattr(bounded_get_retry.time, "sleep", pause)
    response = SimpleNamespace(status_code=status, headers=headers)
    session = Mock()
    session.get.return_value = response

    assert bounded_get_retry.BoundedGetRetry(session).get("https://example.test/jobs") is response
    session.get.assert_called_once()
    pause.assert_not_called()


def test_one_retry_is_shared_across_pages_and_preserves_exact_query(monkeypatch):
    pause = Mock()
    monkeypatch.setattr(bounded_get_retry.time, "sleep", pause)
    url = "https://example.test/jobs"
    transient = SimpleNamespace(status_code=503, url=f"{url}?offset=100", close=Mock())
    success = SimpleNamespace(status_code=200)
    session = Mock()
    session.get.side_effect = [transient, success, requests.ReadTimeout()]
    transport = bounded_get_retry.BoundedGetRetry(session)

    assert transport.get(url, params={"offset": 100}, timeout=5) is success
    assert session.get.call_args_list[0] == session.get.call_args_list[1]
    with pytest.raises(requests.ReadTimeout):
        transport.get(url, params={"offset": 200}, timeout=5)
    assert session.get.call_count == 3
    transient.close.assert_called_once()
    pause.assert_called_once_with(2)
