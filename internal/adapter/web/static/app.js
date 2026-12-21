/* API2MCP Gateway v0.2 management UI (ADR-0015, admin-ui-v0.2.md).
 * Static, dependency-free single-page app. It is only an operations entry:
 * every validation and business rule is delegated to /api/v1/*.
 */
(function () {
  "use strict";

  var API = "/api/v1";
  var app = document.getElementById("app");
  var toast = document.getElementById("toast");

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

  function api(method, path, body) {
    var opts = { method: method, headers: { "Accept": "application/json" } };
    if (body !== undefined) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    }
    return fetch(API + path, opts).then(function (resp) {
      var ct = resp.headers.get("content-type") || "";
      var parse = ct.indexOf("json") >= 0 ? resp.json().then(function (j) { return j; }) : resp.text().then(function (t) { return t ? { text: t } : {}; });
      return parse.then(function (payload) {
        if (!resp.ok) {
          var err = new Error(errorText(payload));
          err.status = resp.status;
          err.payload = payload;
          throw err;
        }
        return payload;
      });
    });
  }

  function showError(err) {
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

  function renderDashboard() {
    setActive("/");
    api("GET", "/dashboard").then(function (d) {
      var cards = [
        ["API Services", d.services], ["Spec Versions", d.spec_versions],
        ["Tool Drafts", d.tool_drafts], ["Published Tools", d.published_tools],
        ["Published Versions", d.published_versions], ["Disabled Tools", d.disabled_tools],
        ["MCP Servers", d.servers], ["Enabled Servers", d.enabled_servers]
      ];
      var html = '<h1>Dashboard</h1><div class="cards">';
      cards.forEach(function (c) {
        html += '<div class="card stat"><div class="muted">' + esc(c[0]) + '</div><div class="value" data-stat="' + esc(c[0]) + '">' + esc(c[1]) + '</div></div>';
      });
      html += '</div><div class="card"><h2>快速入口</h2>' +
        '<div class="row"><button onclick="location.href=\'/ui/services\'">API Registry</button>' +
        '<button class="secondary" onclick="location.href=\'/ui/tools\'">Tool Designer</button>' +
        '<button class="secondary" onclick="location.href=\'/ui/servers\'">MCP Server</button></div></div>';
      app.innerHTML = html;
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
    var html = '<h1>API Registry</h1>' +
      '<div class="card"><div class="row">' +
      '<input id="svc-search" placeholder="搜索名称/描述" value="' + esc(state.search) + '">' +
      '<button id="svc-search-btn">搜索</button>' +
      '<button id="svc-new-btn">新建受管服务</button></div>' +
      '<div id="svc-error"></div>' +
      '<table id="svc-table"><thead><tr><th>ID</th><th>Name</th><th>Base URL</th><th>Status</th><th>Tags</th><th>操作</th></tr></thead><tbody>';
    if (!items.length) {
      html += '</tbody></table><div class="empty" id="svc-empty">暂无服务，点击「新建受管服务」开始。</div>';
    } else {
      items.forEach(function (s) {
        html += '<tr data-id="' + esc(s.ID) + '"><td>' + esc(s.ID) + '</td><td>' + esc(s.Name) + '</td><td>' + esc(s.BaseURL) + '</td>' +
          '<td>' + esc(s.Status) + '</td><td>' + esc((s.Tags || []).join(",")) + '</td>' +
          '<td><button class="secondary" data-act="specs" data-id="' + esc(s.ID) + '">Specs</button> ' +
          '<button class="danger" data-act="delete" data-id="' + esc(s.ID) + '">删除</button></td></tr>';
      });
      html += '</tbody></table>';
    }
    html += '<div class="row"><button class="secondary" id="prev-page">上一页</button><span>第 ' + page.page + ' 页 / 共 ' + page.total + ' 条</span><button class="secondary" id="next-page">下一页</button></div></div>';
    html += '<div class="card" id="svc-form-card"><h2>新建受管服务</h2>' +
      '<div class="row"><label>名称 <input id="svc-name"></label><label>Base URL <input id="svc-url" placeholder="http://127.0.0.1:9090"></label>' +
      '<label>描述 <input id="svc-desc"></label></div>' +
      '<div class="row"><label>标签 <input id="svc-tags" placeholder="a,b"></label><button id="svc-create-btn">创建</button></div></div>';
    html += '<div class="card" id="spec-panel" hidden></div>';
    app.innerHTML = html;

    document.getElementById("svc-search-btn").addEventListener("click", function () {
      state.search = document.getElementById("svc-search").value;
      state.servicePage = 1;
      loadServices();
    });
    document.getElementById("prev-page").addEventListener("click", function () {
      if (state.servicePage > 1) { state.servicePage--; loadServices(); }
    });
    document.getElementById("next-page").addEventListener("click", function () {
      state.servicePage++; loadServices();
    });
    document.getElementById("svc-create-btn").addEventListener("click", function () {
      var body = {
        name: document.getElementById("svc-name").value,
        base_url: document.getElementById("svc-url").value,
        description: document.getElementById("svc-desc").value,
        tags: document.getElementById("svc-tags").value ? document.getElementById("svc-tags").value.split(",") : []
      };
      api("POST", "/services", body).then(function () { showToast("服务已创建"); loadServices(); }).catch(function (e) {
        document.getElementById("svc-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>';
      });
    });
    var delBtns = document.querySelectorAll('button[data-act="delete"]');
    for (var i = 0; i < delBtns.length; i++) {
      delBtns[i].addEventListener("click", function () {
        var id = this.getAttribute("data-id");
        if (!confirm("确认删除服务 " + id + "？有引用时将被后端拒绝。")) return;
        api("DELETE", "/services/" + encodeURIComponent(id)).then(function () { showToast("已删除"); loadServices(); })
          .catch(function (e) { document.getElementById("svc-error").innerHTML = '<div class="error-box">' + esc(e.message) + '</div>'; });
      });
    }
    var specBtns = document.querySelectorAll('button[data-act="specs"]');
    for (var j = 0; j < specBtns.length; j++) {
      specBtns[j].addEventListener("click", function () {
        openSpecPanel(this.getAttribute("data-id"));
      });
    }
    if (specID) openSpecPanel(null, specID);
  }

  function openSpecPanel(serviceID, specID) {
    var panel = document.getElementById("spec-panel");
    panel.hidden = false;
    if (specID) {
      api("GET", "/specs/" + encodeURIComponent(specID) + "/operations?page=1&size=50").then(renderOperations).catch(function (e) {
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
      var html = '<h1>MCP Server</h1><div class="card"><h2>新建 MCP Server</h2><div class="row">' +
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
      var html = '<h1>Tool Designer</h1><div class="card"><div class="row"><span class="muted">工具栏</span></div>' +
        '<div id="tool-error"></div><table id="tool-table"><thead><tr><th>ID</th><th>Name</th><th>Target Server</th><th>Source Operation</th><th>Status</th><th>操作</th></tr></thead><tbody>';
      if (!items.length) {
        html += '</tbody></table><div class="empty" id="tool-empty">暂无 Tool 草稿，可从 API Registry 的 Operation 创建。</div>';
      } else {
        items.forEach(function (t) {
          var id = t.ID || t.id, name = t.Name || t.name, srv = t.TargetServerID || t.target_server_id,
            op = t.SourceOperationID || t.source_operation_id, status = t.Status || t.status;
          html += '<tr><td>' + esc(id) + '</td><td>' + esc(name) + '</td><td>' + esc(srv) + '</td><td>' + esc(op) + '</td><td>' + esc(status) + '</td>' +
            '<td><button class="secondary" data-tool="test" data-id="' + esc(id) + '">测试台</button> ' +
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
            document.getElementById("tool-panel-result").innerHTML = '<div class="card"><h3>测试结果</h3><pre>' +
              esc(JSON.stringify(r, null, 2)) + '</pre></div>';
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
            var pv = r.published_version || {};
            document.getElementById("tool-panel-result").innerHTML = '<div class="card"><h3>已发布 v' + esc(pv.version) + '</h3><pre>' +
              esc(JSON.stringify(pv, null, 2)) + '</pre></div>';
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

  function route() {
    var p = location.pathname.replace(/\/+$/, "") || "/";
    if (p === "/" || p === "/index.html") return renderDashboard();
    if (p === "/ui/services") return renderServices();
    if (p === "/ui/tools") return renderTools();
    if (p === "/ui/servers") return renderServers();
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
