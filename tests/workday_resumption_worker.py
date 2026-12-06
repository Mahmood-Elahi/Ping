"""Spawn-safe fixtures for Workday deadline and transport cancellation tests."""

import time


def deliver_then_stall(pipe, deadline, *, delay=0.0):
    time.sleep(delay)
    pipe.send("first result")
    time.sleep(60)


def trial_worker(pipe, deadline, *, scenario, delay=0.0, **options):
    import json
    import socket

    import requests

    from src.scraper.company_careers.workday_resumption import (
        ReviewedBoard, _listing_url, _run_resumption,
    )
    from src.scraper.company_careers.source_cooldown import source_health_key
    from tests.test_phase4_workday_protocol import item
    from tests.test_workday_telemetry import fake_response, workday_target

    def no_network(*args, **kwargs):
        raise AssertionError("Network forbidden in spawned fixture")

    socket.socket.connect = socket.socket.connect_ex = socket.getaddrinfo = no_network

    class LostTelemetry:
        def __enter__(self):
            return self

        def __exit__(self, *exc):
            pipe.close()

        def send(self, message):
            if message[0] != "post_started":
                pipe.send(message)

        def recv(self):
            return pipe.recv()

    def dispatch(adapter, request, **kwargs):
        assert 0 < kwargs["timeout"] <= 6
        if scenario in {"stall", "lost_telemetry"}:
            time.sleep(60)
        response = fake_response(request, 429 if scenario == "hold" else 200)
        if scenario == "hold":
            response.headers["Retry-After"] = "120"
            response.close = lambda: time.sleep(60)
        elif scenario == "slow_body":
            def never_finishes(*args, **kwargs):
                yield b'{"total":'
                time.sleep(60)
            response.raw = object()
            response._content = False
            response._content_consumed = False
            response.iter_content = never_finishes
        elif scenario == "dashboard":
            offset = json.loads(request.body)["offset"]
            listings = [item(index) for index in range(offset, min(offset + 20, 21))]
            if offset == 0:
                listings[0].update(title="Software Engineering Intern", locationsText="Calgary, Canada")
                listings[1].update(title="Software Engineering Intern", locationsText="Berlin, Germany")
                listings[2].update(title="Classified Systems Software Engineering Intern")
            response._content = json.dumps({"total": 21, "jobPostings": listings}).encode()
        else:
            response._content = json.dumps({"total": 0, "jobPostings": []}).encode()
        return response

    requests.adapters.HTTPAdapter.send = dispatch
    time.sleep(delay)
    if not options:
        target = workday_target("fixture")
        approval = ReviewedBoard(source_health_key(target), _listing_url(target), 2)
        options = dict(
            target=target, approval=approval, cooldown=None, timeout=60, mappings=[],
            options=dict(keywords=None, locations=None, max_jobs_per_company=None, job_filter=None, location_filter=None),
            ready_at=time.monotonic(), paced_until=deadline,
        )
    _run_resumption(
        LostTelemetry() if scenario == "lost_telemetry" else pipe, deadline, **options,
    )


def delayed_until_deadline(pipe, deadline):
    # The hard deadline must include startup, before readiness or transport.
    time.sleep(60)
