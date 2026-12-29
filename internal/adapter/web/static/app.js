/* API2MCP Gateway v0.3 management UI (ADR-0015, admin-api-v0.3.md).
 * Static, dependency-free single-page app. It is only an operations entry:
 * every validation and business rule is delegated to /api/v1/*.
 *
 * v0.3: session login via POST /api/v1/auth/login, CSRF token attached to
 * state-changing requests (X-CSRF-Token), forced first-login password change,
 * logout, and a read-only audit page. The UI is NOT a security boundary:
 * the server enforces authentication, authorization and audit on every call.
 *
 * Scope note (AC-0305-1): this deployment is single-tenant. Tenant isolation
 * is deferred to v0.8 and is not implemented in v0.3.
 */
(function () {
  "use strict";

  var API = "/api/v1";
  var app = document.getElementById("app");
  var toast = document.getElementById("toast");

  // Session state lives in memory only. The CSRF cookie api2mcp_csrf holds
  // the token; admin_jwt is never persisted to storage by the UI.
  var session = { csrf: null, mustChangePassword: false, username: null };

  function esc(s) {
    return String(s == null ? "" : s)
      .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;").replace(/'/g, "&#39;");
  }

  function showToast(msg) {
    if (!toast) return;
    toast.textContent = msg;
    toast.hidden = false;
    setTimeout(function () { toast.hidden = true; }, 2500);
  }

  function errorText(body) {
    if (!body || !body.error) return "请求失败";
    var e = body.error;
    var text = "[" + e.category + "] " + e.code + ": " + e.message;
    if (e.details && e.details.length) {
      text += "\n" + e.details.map(function (d) {
        return " - " + (d.field || d.Field || "") + ": " + (d.reason || d.Reason || "");
      }).join("\n");
    }
    return text;
  }

  function readCookie(name) {
    var parts = document.cookie.split("; ");
    for (var i = 0; i < parts.length; i++) {
      var idx = parts[i].indexOf("=");
      if (idx > 0 && parts[i].substring(0, idx) === name) {
        return decodeURIComponent(parts[i].substring(idx + 1));
      }
    }
    return null;
  }

  function api(method, path, body) {
    var opts = { method: method, headers: { "Accept": "application/json" } };
    if (session.csrf && method !== "GET" && method !== "HEAD") {
      opts.headers["X-CSRF-Token"] = session.csrf;
    }
    if (body !== undefined) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    }
    return fetch(API + path, opts).then(function (resp) {
      var ct = resp.headers.get("content-type") || "";
      var parse = ct.indexOf("json") >= 0 ? resp.json() : resp.text().then(function (t) { return t ? { text: t } : {}; });
      return parse.then(function (payload) {
        if (!resp.ok) {
          var err = new Error(errorText(payload));
          err.status = resp.status;
          err.code = payload && payload.error ? payload.error.code : "";
          err.payload = payload;
          throw err;
        }
        return payload;
      });
    });
  }

  function showError(err) {
    if (err && err.code === "PASSWORD_CHANGE_REQUIRED") {
      renderChangePassword();
      return;
    }
    if (err && (err.status === 401 || err.code === "AUTH_REQUIRED" || err.code === "AUTH_INVALID_CREDENTIAL")) {
      // AC-0301-2: unauthenticated visit to a protected UI page redirects
      // to /login?next=<original URL>; login returns to that page or "/".
      var here = location.pathname + location.search;
      var next = (here === "/login" || here.indexOf("/login?") === 0) ? "/" : here;
      history.replaceState({}, "", "/login?next=" + encodeURIComponent(next));
      return renderLogin(err.message);
    }
    app.innerHTML = '<div class="error-box">' + esc(err && err.message ? err.message : String(err)) + '</div>' +
      '<button id="retry-btn">重试</button>';
    var btn = document.getElementById("retry-btn");
    if (btn) btn.addEventListener("click", route);
  }

  function setActive(path) {
    var links = document.querySelectorAll("#nav a");
    for (var i = 0; i < links.length; i++) {
      var r = links[i].getAttribute("data-route");
      links[i].className = (r === path) ? "active" : "";
    }
  }

  function navigate(path) {
    history.pushState({}, "", path);
    route();
  }

  function goToolDraft(operationId, specVersionID) {
    var params = "?operation=" + encodeURIComponent(operationId) + "&spec=" + encodeURIComponent(specVersionID);
    navigate("/ui/tools" + params);
  }

  function goOperationBrowse(specVersionID) {
    navigate("/ui/services?spec=" + encodeURIComponent(specVersionID));
  }

  // ---- authentication ----

  function renderLogin(message) {
    setActive("");
    var html = '<h1>登录</h1><div class="card" style="max-width:420px">' +
      (message ? '<div class="error-box">' + esc(message) + '</div>' : '') +
      (session.mustChangePassword ? '<div class="error-box">首次登录或密码已重置：请先修改密码后再继续。</div>' : '') +
      '<div class="row"><label>用户名 <input id="login-user" autocomplete="username"></label></div>' +
      '<div class="row"><label>密码 <input id="login-pass" type="password" autocomplete="current-password"></label></div>' +
      '<button id="login-btn">登录</button><div id="login-error"></div>' +
      '<p class="muted" style="margin-top:12px">登录失败 5 次/5 分钟将锁定账号 15 分钟；来源 IP 20 次/5 分钟触发退避。</p>' +
      '</div>';
    app.innerHTML = html;
    var submit = function () {
      var username = document.getElementById("login-user").value;
      var password = document.getElementById("login-pass").value;
      api("POST", "/auth/login", { username: username, password: password }).then(function (res) {
        session.csrf = readCookie("api2mcp_csrf") || res.csrf_token;
        session.username = res.admin_user ? res.admin_user.username : username;
        session.mustChangePassword = !!(res.admin_user && res.admin_user.must_change_password);
        if (session.mustChangePassword) {
          renderChangePassword();
          return;
        }
        showToast("登录成功");
        var next = new URLSearchParams(location.search).get("next");
        if (!next || next.indexOf("/login") === 0) next = "/";
        navigate(next);
      }).catch(function (e) {
        document.getElementById("login-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
      });
    };
    document.getElementById("login-btn").addEventListener("click", submit);
    document.getElementById("login-pass").addEventListener("keydown", function (ev) {
      if (ev.key === "Enter") submit();
    });
  }

  function renderChangePassword() {
    setActive("");
    var html = '<h1>修改密码</h1><div class="card" style="max-width:420px">' +
      '<div class="error-box">首次登录（或密码被重置）后必须修改密码；修改后所有会话与 JWT 立即失效，需要重新登录。</div>' +
      '<div class="row"><label>当前密码 <input id="pw-old" type="password"></label></div>' +
      '<div class="row"><label>新密码 <input id="pw-new" type="password"></label></div>' +
      '<button id="pw-btn">修改密码</button><div id="pw-error"></div></div>';
    app.innerHTML = html;
    document.getElementById("pw-btn").addEventListener("click", function () {
      api("POST", "/auth/password", {
        old_password: document.getElementById("pw-old").value,
        new_password: document.getElementById("pw-new").value
      }).then(function () {
        showToast("密码已修改，请重新登录");
        session.csrf = null;
        session.mustChangePassword = false;
        renderLogin();
      }).catch(function (e) {
        document.getElementById("pw-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
      });
    });
  }

  function logout() {
    api("POST", "/auth/logout").catch(function () {}).then(function () {
      session.csrf = null;
      session.username = null;
      renderLogin();
    });
  }

  function sessionHeader() {
    var who = session.username ? esc(session.username) : "";
    var html = '<div class="row" style="justify-content:flex-end;margin:0 0 8px 0">' +
      '<span class="muted">' + (who ? "当前用户：" + who + "　" : "") + '</span>' +
      '<button class="secondary" id="logout-btn">退出</button></div>';
    return html;
  }

  // ---- pages ----

  function renderDashboard() {
    setActive("/");
    api("GET", "/dashboard").then(function (d) {
      var cards = [
        ["API Services", d.services], ["Spec Versions", d.spec_versions],
        ["Tool Drafts", d.tool_drafts], ["Published Tools", d.published_tools],
        ["Published Versions", d.published_versions], ["Disabled Tools", d.disabled_tools],
        ["MCP Servers", d.servers], ["Enabled Servers", d.enabled_servers]
      ];
      var html = sessionHeader() + '<h1>Dashboard</h1><div class="cards">';
      cards.forEach(function (c) {
        html += '<div class="card stat"><div class="muted">' + esc(c[0]) + '</div><div class="value" data-stat="' + esc(c[0]) + '">' + esc(c[1]) + '</div></div>';
      });
      html += '</div><div class="card"><h2>快速入口</h2>' +
        '<div class="row"><button onclick="location.href=\'/ui/services\'">API Registry</button>' +
        '<button class="secondary" onclick="location.href=\'/ui/tools\'">Tool Designer</button>' +
        '<button class="secondary" onclick="location.href=\'/ui/servers\'">MCP Server</button>' +
        '<button class="secondary" onclick="location.href=\'/ui/audit\'">Audit</button></div></div>' +
        '<div class="card"><h2>部署边界声明</h2><p class="muted">本部署为<b>单租户</b>；租户隔离延后至 v0.8，v0.3 不实现。' +
        '高风险 Tool 的客户端确认提示<b>仅作告知提醒</b>，不是访问控制：网关始终执行授权、限流与审计，确认状态不被读取或信任。</p></div>';
      app.innerHTML = html;
      var btn = document.getElementById("logout-btn");
      if (btn) btn.addEventListener("click", logout);
    }).catch(showError);
  }

  var state = { servicePage: 1, size: 10, search: "" };

  function loadServices() {
    var q = "?page=" + state.servicePage + "&size=" + state.size + "&q=" + encodeURIComponent(state.search || "");
    api("GET", "/services" + q).then(renderServiceList).catch(showError);
  }

  function renderServiceList(page) {
    var items = page.items || [];
    var params = new URLSearchParams(location.search);
    var specID = params.get("spec");
    var html = sessionHeader() + '<h1>API Registry</h1>';
    if (!items.length) {
      html += '<div class="empty">暂无 API Service</div>';
    } else {
      html += '<div class="card"><table id="svc-table"><thead><tr><th>ID</th><th>Name</th><th>Base URL</th><th>Status</th><th>操作</th></tr></thead><tbody>';
      items.forEach(function (s) {
        html += '<tr><td>' + esc(s.ID || s.id) + '</td><td>' + esc(s.Name || s.name) + '</td><td>' + esc(s.BaseURL || s.base_url) + '</td>' +
          '<td>' + esc(s.Status || s.status) + '</td>' +
          '<td><button class="secondary" data-svc-spec="' + esc(s.ID || s.id) + '">Spec / Operations</button></td></tr>';
      });
      html += '</tbody></table></div>';
    }
    html += '<div class="card" id="svc-panel"><h2>导入 OpenAPI Spec</h2>' +
      '<div class="row"><label>Service ID <input id="svc-id"></label><button id="svc-load-btn">打开导入面板</button></div>' +
      '<div id="spec-panel"></div></div>';
    app.innerHTML = html;
    var btn = document.getElementById("logout-btn");
    if (btn) btn.addEventListener("click", logout);
    var loadBtn = document.getElementById("svc-load-btn");
    if (loadBtn) loadBtn.addEventListener("click", function () {
      renderSpecPanel(document.getElementById("svc-id").value);
    });
    var specBtns = document.querySelectorAll("button[data-svc-spec]");
    for (var i = 0; i < specBtns.length; i++) {
      specBtns[i].addEventListener("click", function () {
        renderSpecPanel(this.getAttribute("data-svc-spec"));
      });
    }
    if (specID) renderSpecPanel(null, specID);
  }

  function renderSpecPanel(serviceID, specVersionID) {
    var panel = document.getElementById("spec-panel");
    panel.hidden = false;
    if (specVersionID) {
      api("GET", "/specs/" + encodeURIComponent(specVersionID) + "/operations?page=1&size=50").then(renderOperations).catch(function (e) {
        panel.innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
      });
      return;
    }
    panel.innerHTML = '<h2>为服务 ' + esc(serviceID) + ' 导入本地 Spec</h2>' +
      '<div class="row"><label>版本 <input id="spec-version" placeholder="v1"></label>' +
      '<label>本地路径 <input id="spec-path" placeholder="testdata/openapi/petstore.json"></label>' +
      '<button id="spec-import-btn">导入</button></div><div id="spec-error"></div><div id="ops-area"></div>';
    document.getElementById("spec-import-btn").addEventListener("click", function () {
      api("POST", "/services/" + encodeURIComponent(serviceID) + "/specs", {
        version: document.getElementById("spec-version").value,
        local_path: document.getElementById("spec-path").value
      }).then(function (sv) {
        showToast("Spec 已导入");
        api("GET", "/specs/" + encodeURIComponent(sv.ID) + "/operations?page=1&size=50").then(renderOperations).catch(function (e) {
          document.getElementById("spec-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
        });
      }).catch(function (e) {
        document.getElementById("spec-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
      });
    });
  }

  function renderOperations(page) {
    var area = document.getElementById("ops-area") || document.getElementById("spec-panel");
    var items = page.items || [];
    var html = '<h3>Operations</h3><div class="row"><input id="op-search" placeholder="搜索 path/名称"><select id="op-method"><option value="">全部</option><option>GET</option><option>POST</option></select><button id="op-search-btn">搜索</button></div>';
    if (!items.length) {
      html += '<div class="empty">该 Spec 暂无 Operation</div>';
    } else {
      html += '<table id="op-table"><thead><tr><th>Method</th><th>Path</th><th>operationId</th><th>Summary</th><th>Deprecated</th><th>操作</th></tr></thead><tbody>';
      items.forEach(function (o) {
        var marked = (o.Unsupported && o.Unsupported.length) || (o.unsupported && o.unsupported.length);
        html += '<tr><td>' + esc(o.Method || o.method) + '</td><td>' + esc(o.Path || o.path) + '</td><td>' + esc(o.OperationID || o.operationId) + '</td>' +
          '<td>' + esc(o.Summary || o.summary) + '</td><td>' + (o.Deprecated || o.deprecated ? "是" : "否") + '</td>' +
          '<td>' + (marked ? '<span class="muted">不支持结构，不可创建</span>' : '<button class="secondary" data-op="' + esc(o.OperationID || o.operationId) + '" data-spec="' + esc(o.SpecVersionID || o.spec_version_id || "") + '">创建 Tool 草稿</button>') + '</td></tr>';
      });
      html += '</tbody></table>';
    }
    area.innerHTML = html;
    var btns = area.querySelectorAll("button[data-op]");
    for (var i = 0; i < btns.length; i++) {
      btns[i].addEventListener("click", function () {
        goToolDraft(this.getAttribute("data-op"), this.getAttribute("data-spec"));
      });
    }
  }

  function renderServices() {
    setActive("/ui/services");
    loadServices();
  }

  function renderServers() {
    setActive("/ui/servers");
    api("GET", "/servers?page=1&size=50").then(function (page) {
      var items = page.items || [];
      var html = sessionHeader() + '<h1>MCP Server</h1><div class="card"><h2>新建 MCP Server</h2><div class="row">' +
        '<label>名称 <input id="srv-name"></label><label>Endpoint <input id="srv-endpoint" placeholder="/mcp/sales"></label>' +
        '<button id="srv-create-btn">创建</button></div><div id="srv-error"></div></div>' +
        '<div class="card"><table id="srv-table"><thead><tr><th>ID</th><th>Name</th><th>Endpoint</th><th>Status</th><th>操作</th></tr></thead><tbody>';
      if (!items.length) {
        html += '</tbody></table><div class="empty" id="srv-empty">暂无 MCP Server</div>';
      } else {
        items.forEach(function (s) {
          html += '<tr><td>' + esc(s.ID) + '</td><td>' + esc(s.Name) + '</td><td>' + esc(s.Endpoint) + '</td>' +
            '<td>' + (s.Enabled ? "Enabled" : "Disabled") + '</td>' +
            '<td><button class="secondary" data-srv="cfg" data-id="' + esc(s.ID) + '">Client 配置</button> ' +
            '<button class="secondary" data-srv="toggle" data-id="' + esc(s.ID) + '" data-enabled="' + (s.Enabled ? "1" : "0") + '">' + (s.Enabled ? "停用" : "启用") + '</button></td></tr>';
        });
        html += '</tbody></table>';
      }
      html += '<div id="cfg-area"></div></div>';
      app.innerHTML = html;
      var btn = document.getElementById("logout-btn");
      if (btn) btn.addEventListener("click", logout);

      document.getElementById("srv-create-btn").addEventListener("click", function () {
        api("POST", "/servers", {
          name: document.getElementById("srv-name").value,
          endpoint: document.getElementById("srv-endpoint").value
        }).then(function () { showToast("Server 已创建"); renderServers(); }).catch(function (e) {
          document.getElementById("srv-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
        });
      });
      var cfgBtns = document.querySelectorAll('button[data-srv="cfg"]');
      for (var i = 0; i < cfgBtns.length; i++) {
        cfgBtns[i].addEventListener("click", function () {
          api("GET", "/servers/" + encodeURIComponent(this.getAttribute("data-id")) + "/client-config").then(function (cfg) {
            var area = document.getElementById("cfg-area");
            area.innerHTML = '<div class="card"><h3>Client 连接说明（无凭据）</h3><pre id="client-config">' + esc(cfg.example_config || cfg.ExampleConfig) + '</pre>' +
              '<button class="secondary" id="copy-cfg">复制配置</button></div>';
            document.getElementById("copy-cfg").addEventListener("click", function () {
              var text = cfg.example_config || cfg.ExampleConfig;
              if (navigator.clipboard) navigator.clipboard.writeText(text).then(function () { showToast("已复制"); });
            });
          }).catch(function (e) { document.getElementById("cfg-area").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>'; });
        });
      }
      var toggleBtns = document.querySelectorAll('button[data-srv="toggle"]');
      for (var j = 0; j < toggleBtns.length; j++) {
        toggleBtns[j].addEventListener("click", function () {
          var id = this.getAttribute("data-id");
          var enabled = this.getAttribute("data-enabled") === "1";
          api("POST", "/servers/" + encodeURIComponent(id) + (enabled ? "/disable" : "/enable")).then(function () { renderServers(); })
            .catch(function (e) { document.getElementById("srv-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>'; });
        });
      }
    }).catch(showError);
  }

  function renderTools() {
    setActive("/ui/tools");
    api("GET", "/tools?page=1&size=50").then(function (page) {
      var items = page.items || [];
      var html = sessionHeader() + '<h1>Tool Designer</h1><div class="card"><div class="row"><span class="muted">工具栏</span></div>' +
        '<div id="tool-error"></div><table id="tool-table"><thead><tr><th>ID</th><th>Name</th><th>Target Server</th><th>Source Operation</th><th>Status</th><th>操作</th></tr></thead><tbody>';
      if (!items.length) {
        html += '</tbody></table><div class="empty" id="tool-empty">暂无 Tool 草稿，可从 API Registry 的 Operation 创建。</div>';
      } else {
        items.forEach(function (t) {
          var id = t.ID || t.id, name = t.Name || t.name, srv = t.TargetServerID || t.target_server_id,
            op = t.SourceOperationID || t.source_operation_id, status = t.Status || t.status;
          html += '<tr><td>' + esc(id) + '</td><td>' + esc(name) + '</td><td>' + esc(srv) + '</td><td>' + esc(op) + '</td><td>' + esc(status) + '</td>' +
            '<td><button class="secondary" data-tool="test" data-id="' + esc(id) + '">测试台</button> ' +
            '<button class="secondary" data-tool="policy" data-id="' + esc(id) + '">风险策略</button> ' +
            '<button class="secondary" data-tool="publish" data-id="' + esc(id) + '">发布</button> ' +
            '<button class="secondary" data-tool="mappings" data-id="' + esc(id) + '">映射</button> ' +
            '<button class="danger" data-tool="delete" data-id="' + esc(id) + '">删除</button></td></tr>';
        });
        html += '</tbody></table>';
      }
      html += '</div><div class="card" id="tool-panel"><h2>Tool 设计</h2><p class="muted">从 API Registry 选择 Operation 后，在此填写名称、描述与目标 Server；参数/输出映射与发布由后端校验。</p>' +
        '<div class="row"><label>名称 <input id="tool-name"></label><label>目标 Server ID <input id="tool-server"></label><label>来源 Operation ID <input id="tool-op"></label></div>' +
        '<div class="row"><label>描述 <input id="tool-desc"></label><label>来源 Spec Version ID <input id="tool-spec"></label><button id="tool-create-btn">创建草稿</button></div>' +
        '<div id="tool-panel-result"></div></div>';
      app.innerHTML = html;
      var btn = document.getElementById("logout-btn");
      if (btn) btn.addEventListener("click", logout);

      var params = new URLSearchParams(location.search);
      if (params.get("operation")) document.getElementById("tool-op").value = params.get("operation");
      if (params.get("spec")) document.getElementById("tool-spec").value = params.get("spec");

      document.getElementById("tool-create-btn").addEventListener("click", function () {
        var body = {
          name: document.getElementById("tool-name").value,
          description: document.getElementById("tool-desc").value,
          target_server_id: document.getElementById("tool-server").value,
          source_operation_id: document.getElementById("tool-op").value,
          source_spec_version_id: document.getElementById("tool-spec").value
        };
        api("POST", "/tools", body).then(function (draft) {
          showToast("草稿已创建：" + (draft.id || ""));
          renderTools();
        }).catch(function (e) {
          document.getElementById("tool-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
        });
      });
      var testBtns = document.querySelectorAll('button[data-tool="test"]');
      for (var i = 0; i < testBtns.length; i++) {
        testBtns[i].addEventListener("click", function () {
          var id = this.getAttribute("data-id");
          var argsText = prompt("输入 JSON 参数", "{}");
          if (argsText == null) return;
          var args;
          try { args = JSON.parse(argsText); } catch (e) { alert("参数不是合法 JSON"); return; }
          api("POST", "/tools/" + encodeURIComponent(id) + "/test", { arguments: args }).then(function (r) {
            document.getElementById("tool-panel-result").innerHTML = '<div class="card"><h3>测试结果</h3><p class="muted">测试调用写入 test=true 审计，限流键为 test:{管理员ID}+tool_id，与生产调用隔离。</p><pre>' +
              esc(JSON.stringify(r, null, 2)) + '</pre></div>';
          }).catch(function (e) {
            document.getElementById("tool-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
          });
        });
      }
      var polBtns = document.querySelectorAll('button[data-tool="policy"]');
      for (var p = 0; p < polBtns.length; p++) {
        polBtns[p].addEventListener("click", function () {
          var id = this.getAttribute("data-id");
          api("GET", "/tools/" + encodeURIComponent(id) + "/policy").then(function (pol) {
            document.getElementById("tool-panel-result").innerHTML = '<div class="card"><h3>风险策略</h3><pre>' +
              esc(JSON.stringify(pol, null, 2)) + '</pre></div>';
          }).catch(function (e) {
            document.getElementById("tool-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
          });
        });
      }
      var pubBtns = document.querySelectorAll('button[data-tool="publish"]');
      for (var j = 0; j < pubBtns.length; j++) {
        pubBtns[j].addEventListener("click", function () {
          var id = this.getAttribute("data-id");
          api("POST", "/tools/" + encodeURIComponent(id) + "/publish").then(function (r) {
            document.getElementById("tool-panel-result").innerHTML = '<div class="card"><h3>发布结果</h3><pre>' +
              esc(JSON.stringify(r, null, 2)) + '</pre></div>';
            showToast("已发布");
          }).catch(function (e) {
            document.getElementById("tool-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
          });
        });
      }
      var mapBtns = document.querySelectorAll('button[data-tool="mappings"]');
      for (var k = 0; k < mapBtns.length; k++) {
        mapBtns[k].addEventListener("click", function () {
          var id = this.getAttribute("data-id");
          api("GET", "/tools/" + encodeURIComponent(id) + "/mappings").then(function (m) {
            document.getElementById("tool-panel-result").innerHTML = '<div class="card"><h3>当前映射</h3><pre>' +
              esc(JSON.stringify(m, null, 2)) + '</pre></div>';
          }).catch(function (e) {
            document.getElementById("tool-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
          });
        });
      }
      var delBtns = document.querySelectorAll('button[data-tool="delete"]');
      for (var d = 0; d < delBtns.length; d++) {
        delBtns[d].addEventListener("click", function () {
          var id = this.getAttribute("data-id");
          if (!confirm("确认删除草稿 " + id + "？已有关联或发布版本时将被后端拒绝。")) return;
          api("DELETE", "/tools/" + encodeURIComponent(id)).then(function () { showToast("已删除"); renderTools(); })
            .catch(function (e) { document.getElementById("tool-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>'; });
        });
      }
    }).catch(showError);
  }

  // ---- audit (read-only) ----

  function renderAudit() {
    setActive("/ui/audit");
    var html = sessionHeader() + '<h1>Audit（只读）</h1>' +
      '<div class="card"><div class="row">' +
      '<label>action <input id="aud-action"></label>' +
      '<label>actor_type <select id="aud-actor"><option value=""></option><option>admin_user</option><option>client</option><option>system</option><option>anonymous</option></select></label>' +
      '<label>outcome <select id="aud-outcome"><option value=""></option><option>success</option><option>denied</option><option>failure</option></select></label>' +
      '<label>test <select id="aud-test"><option value=""></option><option value="true">true</option><option value="false">false</option></select></label>' +
      '<button id="aud-btn">查询</button></div>' +
      '<p class="muted">审计为只插不改：本页面仅查询；每次查询自身会写入一条 audit.read 事件（仅过滤键摘要，不含值）。时间跨度上限 90 天，size ≤ 200。</p>' +
      '<div id="aud-error"></div><div id="aud-area"></div></div>';
    app.innerHTML = html;
    var btn = document.getElementById("logout-btn");
    if (btn) btn.addEventListener("click", logout);
    document.getElementById("aud-btn").addEventListener("click", function () {
      var params = [];
      var action = document.getElementById("aud-action").value;
      var actor = document.getElementById("aud-actor").value;
      var outcome = document.getElementById("aud-outcome").value;
      var test = document.getElementById("aud-test").value;
      if (action) params.push("action=" + encodeURIComponent(action));
      if (actor) params.push("actor_type=" + encodeURIComponent(actor));
      if (outcome) params.push("outcome=" + encodeURIComponent(outcome));
      if (test) params.push("test=" + encodeURIComponent(test));
      params.push("page=1&size=50");
      api("GET", "/audit?" + params.join("&")).then(function (page) {
        var items = page.items || [];
        var body = '<table><thead><tr><th>audit_id</th><th>occurred_at</th><th>actor</th><th>action</th><th>resource</th><th>outcome</th><th>reason_code</th><th>test</th></tr></thead><tbody>';
        if (!items.length) {
          body = '<div class="empty">无匹配审计事件</div>';
        } else {
          items.forEach(function (e) {
            body += '<tr><td>' + esc(e.audit_id) + '</td><td>' + esc(e.occurred_at) + '</td>' +
              '<td>' + esc(e.actor_type + ":" + e.actor_id) + '</td><td>' + esc(e.action) + '</td>' +
              '<td>' + esc(e.resource_type + ":" + e.resource_id) + '</td><td>' + esc(e.outcome) + '</td>' +
              '<td>' + esc(e.reason_code || "") + '</td><td>' + (e.test ? "true" : "false") + '</td></tr>';
          });
          body += '</tbody></table>';
        }
        document.getElementById("aud-area").innerHTML = '<p class="muted">total=' + esc(page.total) + '</p>' + body;
      }).catch(function (e) {
        // AC-0301-2: 401 on the audit query must follow the global redirect
        // path instead of an inline error box.
        if (e && (e.status === 401 || e.code === "AUTH_REQUIRED")) return showError(e);
        document.getElementById("aud-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
      });
    });
  }

  function route() {
    var p = location.pathname.replace(/\/+$/, "") || "/";
    if (p === "/login" || p === "/index.html" && location.hash === "#login") return renderLogin();
    if (p === "/" || p === "/index.html") return renderDashboard();
    if (p === "/ui/services") return renderServices();
    if (p === "/ui/tools") return renderTools();
    if (p === "/ui/servers") return renderServers();
    if (p === "/ui/audit") return renderAudit();
    app.innerHTML = '<div class="error-box">页面不存在：' + esc(p) + '</div>';
  }

  document.addEventListener("click", function (ev) {
    var a = ev.target.closest ? ev.target.closest("#nav a") : null;
    if (!a) return;
    ev.preventDefault();
    navigate(a.getAttribute("href"));
  });
  window.addEventListener("popstate", route);
  route();
})();
