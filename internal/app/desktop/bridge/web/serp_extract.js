(() => {
  if (window.__plumeSERPInstalled) return;

  const defineProp = Object.defineProperty;
  const stringifyJSON = JSON.stringify;
  const arrayFrom = Array.from;

  function lockProp(name, value) {
    try {
      defineProp(window, name, {
        value,
        writable: false,
        configurable: false,
        enumerable: false,
      });
    } catch (_) {}
  }

  lockProp("__plumeSERPInstalled", true);

  function cleanText(s, maxLen) {
    const t = String(s || "").replace(/\s+/g, " ").trim();
    if (maxLen > 0 && t.length > maxLen) return t.slice(0, maxLen).trim();
    return t;
  }

  function absHTTP(href) {
    const raw = String(href || "").trim();
    if (!raw || raw.startsWith("#") || raw.startsWith("javascript:") || raw.startsWith("mailto:")) {
      return "";
    }
    try {
      const u = new URL(raw, location.href);
      if (u.protocol !== "http:" && u.protocol !== "https:") return "";
      return u.href;
    } catch (_) {
      return "";
    }
  }

  function detectChallengeSignals() {
    const inputs = [];
    const widgets = [];
    const href = String(location.href || "").toLowerCase();
    const title = String(document.title || "");
    const bodyText = cleanText(document.body ? document.body.innerText : "", 1200).toLowerCase();

    if (
      href.includes("google.com/sorry") ||
      href.includes("/challenge") ||
      bodyText.includes("please solve the challenge") ||
      bodyText.includes("one last step") ||
      bodyText.includes("unusual traffic from your computer") ||
      bodyText.includes("检测到异常流量") ||
      bodyText.includes("verify you are human") ||
      bodyText.includes("请完成人机验证")
    ) {
      widgets.push({
        tag: "div",
        src: location.href,
        className: "cf-turnstile",
        title: title || "verification challenge",
        text: bodyText.slice(0, 80),
        visible: true,
        width: 300,
        height: 80,
      });
    }
    try {
      document.querySelectorAll("iframe, div[class*='captcha'], div[class*='turnstile'], div[class*='geetest'], div[id*='captcha'], div[id*='tcaptcha'], div[class*='nc-container']").forEach(node => {
        const st = window.getComputedStyle(node);
        if (st && (st.display === "none" || st.visibility === "hidden")) return;
        widgets.push({
          tag: node.tagName.toLowerCase(),
          src: node.getAttribute("src") || "",
          id: node.id || "",
          className: typeof node.className === "string" ? node.className : "",
          title: node.getAttribute("title") || "",
          text: cleanText(node.textContent, 80),
          visible: true,
          width: 200,
          height: 80,
        });
      });
    } catch (_) {}
    return { url: location.href, title, inputs, widgets };
  }

  function pushUnique(list, seen, item, limit) {
    if (!item || !item.url || list.length >= limit) return;
    const key = item.url.replace(/\/$/, "");
    if (seen.has(key)) return;
    seen.add(key);
    list.push({
      title: cleanText(item.title, 180),
      url: item.url,
      snippet: cleanText(item.snippet, 360),
      publishedAt: cleanText(item.publishedAt, 64),
    });
  }

  function extractBing(limit) {
    const sources = [];
    const seen = new Set();
    const answerParts = [];

    // 1. 天气/即时答案/实体摘要卡片（严禁误抓 .b_rs / .b_vList 相关搜索词表）
    const weatherEl = document.querySelector("#wtr_card, #wtr_main, .wtr_card, [data-tag='Weather']");
    if (weatherEl) {
      const wt = cleanText(weatherEl.innerText, 500);
      if (wt) answerParts.push(wt);
    }
    const ansSelectors = [
      ".b_focusTextLarge",
      ".b_focusTextMedium",
      ".rwrl",
      ".cc_output",
      "#rc_container",
      ".d_ans",
      ".b_entityTP .b_snippet",
    ];
    for (const sel of ansSelectors) {
      if (answerParts.join("\n").length >= 700) break;
      try {
        const el = document.querySelector(sel);
        if (!el || el.closest(".b_ad, .b_adTop, .b_adBottom, .b_rs")) continue;
        const txt = cleanText(el.innerText, 400);
        if (txt && !answerParts.some(p => p.includes(txt))) {
          answerParts.push(txt);
        }
      } catch (_) {}
    }

    // 2. 新闻专用页与顶部新闻卡片
    try {
      const newsCards = document.querySelectorAll(".news-card, .news_card, #algocore .news-card, .na_cnt");
      for (const card of newsCards) {
        if (sources.length >= limit) break;
        const a = card.querySelector("a.title[href], a[href]");
        if (!a) continue;
        const u = absHTTP(a.getAttribute("href") || a.href);
        const title = cleanText(a.innerText || a.getAttribute("title"), 180);
        if (!u || !title) continue;
        const snEl = card.querySelector(".snippet, .na_desc, p");
        const dtEl = card.querySelector(".source span[aria-label], .source, .news_dt, time");
        pushUnique(sources, seen, {
          title,
          url: u,
          snippet: snEl ? snEl.innerText : "",
          publishedAt: dtEl ? dtEl.innerText : "",
        }, limit);
      }
    } catch (_) {}

    // 3. 必应自然搜索结果（跳过所有广告节点，优先 h2 精准标题，跳过面包屑链接文本）
    try {
      const algos = document.querySelectorAll("#b_results > li.b_algo, li.b_algo");
      for (const li of algos) {
        if (sources.length >= limit) break;
        if (li.classList.contains("b_ad") || li.closest(".b_ad, .b_adTop, .b_adBottom")) continue;
        const h2 = li.querySelector("h2");
        const a = (h2 && h2.querySelector("a[href]")) || li.querySelector(".b_title a[href]") || li.querySelector("a[href]");
        if (!a) continue;
        const u = absHTTP(a.getAttribute("href") || a.href);
        const title = cleanText((h2 && h2.innerText) || a.innerText, 180);
        if (!u || !title) continue;
        const dtEl = li.querySelector(".news_dt, span.news_dt, time");
        const pub = dtEl ? cleanText(dtEl.innerText, 48) : "";
        let snippet = "";
        const cap = li.querySelector(".b_caption p, .b_algoSlug, .b_lineclamp4, .b_lineclamp3, .b_lineclamp2, p");
        if (cap) {
          snippet = cleanText(cap.innerText, 360);
          if (pub && snippet.startsWith(pub)) {
            snippet = cleanText(snippet.slice(pub.length).replace(/^[\s·\-—]+/, ""), 360);
          }
        }
        pushUnique(sources, seen, { title, url: u, snippet, publishedAt: pub }, limit);
      }
    } catch (_) {}

    return { answer: cleanText(answerParts.join("\n"), 800), sources };
  }

  function extractGoogle(limit) {
    const sources = [];
    const seen = new Set();
    const answerParts = [];

    const wob = document.querySelector("#wob_wc");
    if (wob) {
      const wt = cleanText(wob.innerText, 400);
      if (wt) answerParts.push(wt);
    }
    const feat = document.querySelector("[data-attrid='wa:/description'], .IZ6rdc, [data-tts='answers']");
    if (feat) {
      const ft = cleanText(feat.innerText, 500);
      if (ft) answerParts.push(ft);
    }

    try {
      const blocks = document.querySelectorAll("#rso div.g, #search div.g, #rso [data-hveid]");
      for (const blk of blocks) {
        if (sources.length >= limit) break;
        const h3 = blk.querySelector("h3");
        const a = h3 ? h3.closest("a[href]") || blk.querySelector("a[href]") : null;
        if (!h3 || !a) continue;
        const u = absHTTP(a.getAttribute("href") || a.href);
        if (!u || u.includes("google.com/search?")) continue;
        const snEl = blk.querySelector(".VwiC3b, [data-sncf], div[style*='-webkit-line-clamp']");
        pushUnique(sources, seen, {
          title: h3.innerText,
          url: u,
          snippet: snEl ? snEl.innerText : "",
          publishedAt: "",
        }, limit);
      }
    } catch (_) {}

    return { answer: cleanText(answerParts.join("\n"), 800), sources };
  }

  function extractDDG(limit) {
    const sources = [];
    const seen = new Set();
    try {
      const cards = document.querySelectorAll("article[data-testid='result'], .result");
      for (const card of cards) {
        if (sources.length >= limit) break;
        const a = card.querySelector("a[data-testid='result-title-a'][href], a.result__a[href]");
        if (!a) continue;
        const u = absHTTP(a.getAttribute("href") || a.href);
        const snEl = card.querySelector("[data-result='snippet'], .result__snippet");
        pushUnique(sources, seen, {
          title: a.innerText,
          url: u,
          snippet: snEl ? snEl.innerText : "",
          publishedAt: "",
        }, limit);
      }
    } catch (_) {}
    return { answer: "", sources };
  }

  function extractBaidu(limit) {
    const sources = [];
    const seen = new Set();
    try {
      const cards = document.querySelectorAll("#content_left .result, #content_left .c-container");
      for (const card of cards) {
        if (sources.length >= limit) break;
        if (card.querySelector("[data-tuiguang], .ec_tuiguang_pplink")) continue;
        const a = card.querySelector("h3 a[href]");
        if (!a) continue;
        const u = absHTTP(a.getAttribute("href") || a.href);
        const snEl = card.querySelector(".c-abstract, [class*='content-right'], .c-span-last, p");
        pushUnique(sources, seen, {
          title: a.innerText,
          url: u,
          snippet: snEl ? snEl.innerText : "",
          publishedAt: "",
        }, limit);
      }
    } catch (_) {}
    return { answer: "", sources };
  }

  function extractGeneric(limit) {
    const sources = [];
    const seen = new Set();
    const curHost = location.hostname.toLowerCase();
    const root = document.querySelector("main, #b_results, #search, #content_left, [role='main']") || document.body;
    if (!root) return { answer: "", sources };
    try {
      const anchors = root.querySelectorAll("h2 a[href], h3 a[href]");
      for (const a of anchors) {
        if (sources.length >= limit) break;
        const u = absHTTP(a.getAttribute("href") || a.href);
        const title = cleanText(a.innerText, 180);
        if (!u || title.length < 4) continue;
        try {
          const parsed = new URL(u);
          if (parsed.hostname.toLowerCase() === curHost && parsed.pathname.includes("/search")) continue;
        } catch (_) {}
        const container = a.closest("li, article, section, div");
        let snippet = "";
        if (container) {
          snippet = cleanText(container.innerText.replace(title, ""), 300);
        }
        pushUnique(sources, seen, { title, url: u, snippet, publishedAt: "" }, limit);
      }
    } catch (_) {}
    return { answer: "", sources };
  }

  function extractSERP(engineID, maxResults) {
    const limit = Math.max(1, Math.min(20, (maxResults | 0) || 8));
    const eng = String(engineID || "bing").toLowerCase();
    const host = String(location.hostname || "").toLowerCase();
    const wall = detectChallengeSignals();

    let res = { answer: "", sources: [] };
    if (eng === "bing" || host.endsWith("bing.com")) {
      res = extractBing(limit);
    } else if (eng === "google" || host.includes("google.")) {
      res = extractGoogle(limit);
    } else if (eng === "duckduckgo" || host.includes("duckduckgo.com")) {
      res = extractDDG(limit);
    } else if (eng === "baidu" || host.includes("baidu.com")) {
      res = extractBaidu(limit);
    }
    if (res.sources.length === 0 && document.readyState !== "loading") {
      const fallback = extractGeneric(limit);
      if (fallback.sources.length > 0) {
        res.sources = fallback.sources;
      }
    }

    const ready = res.sources.length > 0 || res.answer.length > 0 || wall.widgets.length > 0;
    return stringifyJSON({
      stale: !!window.__plumeSlotStale,
      ready,
      readyState: String(document.readyState || ""),
      engine: eng,
      url: String(location.href || ""),
      title: String(document.title || ""),
      answer: res.answer,
      sources: res.sources,
      wallSignals: wall,
    });
  }

  function extractArticle(maxChars) {
    const limit = Math.max(1000, Math.min(200000, (maxChars | 0) || 120000));
    const wall = detectChallengeSignals();
    const root = document.querySelector("article, main, [role='main']") || document.body || document.documentElement;
    if (!root) {
      return stringifyJSON({
        stale: !!window.__plumeSlotStale,
        ready: false,
        readyState: String(document.readyState || ""),
        url: String(location.href || ""),
        title: String(document.title || ""),
        html: "",
        text: "",
        wallSignals: wall,
      });
    }
    let html = "";
    let text = "";
    try {
      const clone = root.cloneNode(true);
      clone.querySelectorAll("script, style, noscript, svg, template, iframe, nav, footer, aside, [aria-hidden='true']").forEach(n => n.remove());
      html = String(clone.innerHTML || "").trim();
      if (html.length > limit) html = html.slice(0, limit);
      text = cleanText(root.innerText || "", limit);
    } catch (_) {
      text = cleanText(document.body ? document.body.innerText : "", limit);
    }
    const ready = (text.length >= 60 || document.readyState === "complete") && document.readyState !== "loading";
    return stringifyJSON({
      stale: !!window.__plumeSlotStale,
      ready,
      readyState: String(document.readyState || ""),
      url: String(location.href || ""),
      title: String(document.title || ""),
      html,
      text,
      wallSignals: wall,
    });
  }

  lockProp("__plumeExtractSERP", extractSERP);
  lockProp("__plumeExtractArticle", extractArticle);
})();
