import json

import pytest
from httpx import ASGITransport, AsyncClient

from mindctl_laya.questions import QUESTIONS

from mindctl_laya.app import Settings, create_app

from .conftest import FakeAgent, Loader, auth, valid_request, wait_until_ready


@pytest.mark.anyio
async def test_classify_requires_token_and_emits_all_six_answers(client):
    unauthorized = await client.post("/v1/classify", json=valid_request())
    assert unauthorized.status_code == 401

    response = await client.post("/v1/classify", headers=auth(), json=valid_request())
    assert response.status_code == 200
    body = response.json()
    assert body["schema_version"] == "mindctl.classifier.v1"
    assert body["classifier"] == {
        "name": "laya",
        "repository": "convaiinnovations/laya",
        "revision": "5e7b2b1b8ca2ecdd3f2322d94069c9b6ce7e844b",
        "variant": "typed-decisions",
    }
    assert set(body["answers"]) == {
        "minimum_tier",
        "task_type",
        "reasoning_required",
        "coding_required",
        "blast_radius",
        "underspecified",
    }


@pytest.mark.anyio
async def test_rejects_unknown_input_and_oversized_body(client):
    unknown = valid_request()
    unknown["unexpected"] = True
    response = await client.post("/v1/classify", headers=auth(), json=unknown)
    assert response.status_code == 422
    assert "private prompt" not in response.text

    unsupported_schema = valid_request()
    unsupported_schema["schema_version"] = "private prompt unsupported schema"
    response = await client.post("/v1/classify", headers=auth(), json=unsupported_schema)
    assert response.status_code == 422
    assert "private prompt" not in response.text

    body = valid_request()
    body["state"]["prompt"] = "x" * ((1 << 20) + 1)
    response = await client.post("/v1/classify", headers=auth(), content=json.dumps(body))
    assert response.status_code == 413


@pytest.mark.anyio
async def test_answers_only_the_asked_questions_from_only_the_prompt():
    agent = FakeAgent()
    app = create_app(Settings(token="test-token"), Loader(agent))
    async with app.router.lifespan_context(app):
        async with AsyncClient(transport=ASGITransport(app=app), base_url="http://test") as client:
            await wait_until_ready(client)
            response = await client.post("/v1/classify", headers=auth(), json=valid_request() | {"questions": ["minimum_tier"]})
            assert response.status_code == 200 and set(response.json()["answers"]) == {"minimum_tier"}
            for bad in ([], ["private prompt"]):
                rejected = await client.post("/v1/classify", headers=auth(), json=valid_request() | {"questions": bad})
                assert rejected.status_code == 422 and "private prompt" not in rejected.text
    assert agent.states == [{"prompt": valid_request()["state"]["prompt"]}]


def test_questions_are_exactly_the_fixed_six_requirement_signals():
    assert set(QUESTIONS) == {
        "minimum_tier",
        "task_type",
        "reasoning_required",
        "coding_required",
        "blast_radius",
        "underspecified",
    }
    assert QUESTIONS["minimum_tier"]["type"] == "choice"
    assert set(QUESTIONS["minimum_tier"]["criteria"]) == {f"T{i}" for i in range(7)}
    assert QUESTIONS["task_type"]["type"] == "choice"
    assert len(QUESTIONS["task_type"]["criteria"]) == 8
    assert [QUESTIONS[name]["type"] for name in ("reasoning_required", "coding_required", "blast_radius")] == ["score", "score", "score"]
    assert QUESTIONS["underspecified"]["type"] == "noul"
