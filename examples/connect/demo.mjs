// Local, single-user example. A web service should keep pending per application session.
import {readFileSync} from "node:fs";
import {createServer} from "node:http";
import {createClient} from "./connect.mjs";

if (!process.argv[2]) {
  console.error("用法：node examples/connect/demo.mjs https://gateway.example.com");
  process.exit(1);
}
const port = Number(process.argv[3] || 4176);
const host = "127.0.0.1:" + port;
const origin = "http://" + host;
const client = createClient({
  gateway: process.argv[2], redirectURI: origin + "/",
  id: "thirdparty_connect_demo", name: "百川阁接入示例",
});
const page = readFileSync(new URL("./index.html", import.meta.url));
const script = readFileSync(new URL("./page.js", import.meta.url));
let pending;

createServer(async (req, res) => {
  res.setHeader("Cache-Control", "no-store");
  res.setHeader("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'");
  res.setHeader("Referrer-Policy", "same-origin");
  res.setHeader("Content-Type", "text/plain; charset=utf-8");
  if (req.headers.host !== host) return res.writeHead(403).end();
  if (req.method === "GET" && req.url === "/") {
    return res.writeHead(200, {"Content-Type": "text/html; charset=utf-8"}).end(page);
  }
  if (req.method === "GET" && req.url === "/page.js") {
    return res.writeHead(200, {"Content-Type": "text/javascript; charset=utf-8"}).end(script);
  }
  if (req.method !== "POST" || req.headers.origin !== origin) return res.writeHead(403).end();

  try {
    if (req.url === "/start") {
      const attempt = await client.authorize();
      pending = attempt.pending;
      return res.end(attempt.url);
    }
    if (req.url !== "/finish") return res.writeHead(404).end();
    let fragment = "";
    for await (const chunk of req) {
      fragment += chunk;
      if (fragment.length > 4096) return res.writeHead(413).end();
    }
    const attempt = pending;
    pending = undefined;
    const config = await client.exchange(attempt, fragment);
    if (!config) return res.end("已取消授权。");
    // Validate the connection without making an inference request or returning the key.
    const models = await fetch(config.base_url + "/models", {
      headers: {Authorization: "Bearer " + config.api_key},
      signal: AbortSignal.timeout(15000), redirect: "error",
    });
    if (!models.ok) return res.end("已领取 Key，模型列表读取失败。请检查账户和网关状态。");
    const {data} = await models.json();
    res.end("已连接，你的账户可用 " + data.length + " 个模型。");
  } catch {
    res.writeHead(400).end("连接未完成，请检查网关地址后重新连接。");
  }
}).listen(port, "127.0.0.1", () => console.log("请打开 " + origin + "/"));
