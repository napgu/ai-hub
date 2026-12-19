import assert from "node:assert/strict";
import {createHash} from "node:crypto";
import test from "node:test";
import {createClient} from "./connect.mjs";

const options = {
  gateway: "https://gateway.example", id: "thirdparty_writer",
  name: "写作 & 编辑", redirectURI: "https://app.example/return",
};
const client = createClient(options);
const config = {app_id: options.id, base_url: options.gateway + "/v1", api_key: "test-only"};

test("new state and S256 challenge per request, verifier only in POST", async (t) => {
  const {url, pending} = await client.authorize();
  const next = await client.authorize();
  assert.notEqual(next.pending.state, pending.state);
  assert.notEqual(next.pending.verifier, pending.verifier);
  assert.match(pending.verifier, /^[\w-]{43}$/);
  assert.ok(!url.includes(pending.verifier));
  const target = new URL(url);
  assert.equal(target.origin + target.pathname, options.gateway + "/connect/authorize");
  assert.deepEqual(Object.fromEntries(target.searchParams), {
    id: options.id, name: options.name, redirect_uri: options.redirectURI, state: pending.state,
    code_challenge: createHash("sha256").update(pending.verifier).digest("base64url"),
  });
  const request = t.mock.method(globalThis, "fetch", async (endpoint, init) => {
    assert.equal(endpoint.href, options.gateway + "/api/connect/exchange");
    assert.equal(init.method, "POST");
    assert.equal(init.redirect, "error");
    assert.equal(init.credentials, "omit");
    assert.deepEqual(JSON.parse(init.body), {code: "ticket", code_verifier: pending.verifier});
    return Response.json(config);
  });
  assert.deepEqual(await client.exchange(pending, "#code=ticket&state=" + pending.state), config);
  assert.equal(request.mock.callCount(), 1);
});

test("reject mismatched or ambiguous callback before exchange, respect cancellation", async (t) => {
  const request = t.mock.method(globalThis, "fetch", () => assert.fail());
  const {pending} = await client.authorize();
  const prefix = "#state=" + pending.state + "&";
  for (const fragment of ["#code=ticket", "#state=wrong&code=ticket", prefix + "state=other&code=ticket",
    prefix + "code=one&code=two", prefix + "error=access_denied&code=ticket"]) {
    await assert.rejects(client.exchange(pending, fragment));
  }
  assert.equal(await client.exchange(pending, prefix + "error=access_denied"), null);
  assert.equal(request.mock.callCount(), 0);
});

test("reject wrong app or gateway and do not retry used codes", async (t) => {
  const {pending} = await client.authorize();
  const responses = [
    Response.json({...config, app_id: "another_app"}),
    Response.json({...config, base_url: "https://other.example/v1"}),
    Response.json({error: {message: "expired"}}, {status: 410}),
  ];
  const request = t.mock.method(globalThis, "fetch", async () => responses.shift());
  for (let i = 0; i < 3; i++) {
    await assert.rejects(client.exchange(pending, "#code=ticket&state=" + pending.state));
  }
  assert.equal(request.mock.callCount(), 3);
});

test("allow loopback development, reject insecure public addresses or embedded credentials", () => {
  createClient({...options, redirectURI: "http://127.0.0.1:4176/"});
  for (const address of ["http://app.example", "https://u:p@app.example", "javascript:alert(1)", "https://app.example/#bad"]) {
    assert.throws(() => createClient({...options, gateway: address}));
    assert.throws(() => createClient({...options, redirectURI: address}));
  }
});
