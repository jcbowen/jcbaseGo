/**
 * jcbaseGo 拼图验证码前端脚本（纯原生 JS，无框架依赖、无构建步骤）
 *
 * 由服务端经 go:embed 内嵌并通过 /captcha.js 路由下发，页面引入方式：
 *
 *   <script src="/api/system/auth/captcha.js"></script>
 *   <div id="captcha-box"></div>
 *   <script>
 *     var captcha = PuzzleCaptcha.mount('#captcha-box', {
 *       // 校验通过回调：拿到一次性票据，随登录请求提交 captcha_ticket
 *       onVerified: function (ticket) {}
 *     });
 *     // 登录失败、票据过期时可调用 captcha.reset() 重新取图
 *   </script>
 *
 * 接口地址默认按脚本自身 URL 推断（captcha.js 同目录下的 /captcha 与 /captcha/verify），
 * 天然兼容反向代理子路径部署；接口路径不一致时可通过 options 传入 apiBase 覆盖。
 * 响应解析默认按 { code, message, data } 约定（code === 200 视为成功），
 * 响应格式不同的项目可通过 options.parse 自定义。
 */
(function (global) {
  'use strict';

  // 记录脚本自身地址：加载阶段 document.currentScript 尚有效，此后统一使用
  var SCRIPT_SRC = global.document && global.document.currentScript ? global.document.currentScript.src : '';

  // 轨迹采样点上限：超过后按半数抽稀（保留首尾），保证请求体积有界且时间剖面不失真
  var MAX_TRAJECTORY_POINTS = 200;
  // 拖拽距离低于该值视为误触，直接归位不消耗校验次数
  var MIN_DRAG_DISTANCE = 8;

  // 内联 SVG 图标（替代图标库，保持零依赖）
  var ICONS = {
    refresh: '<svg viewBox="0 0 1024 1024" width="16" height="16" fill="currentColor"><path d="M909.1 209.3l-56.4 44.1C775.8 155.1 653.9 96 512 96 282.2 96 96 282.2 96 512s186.2 416 416 416c141.5 0 263.1-58.9 340.3-156.8l-56.3-44.2C737.6 802.7 632.4 848 512 848 335.3 848 192 704.7 192 528s143.3-320 320-320c112.9 0 209.7 58.4 266.4 146.7l-92.1 71.9 273.6 51.9-50.8-268.3z"/></svg>',
    check: '<svg viewBox="0 0 1024 1024" width="18" height="18" fill="currentColor"><path d="M512 64C264.6 64 64 264.6 64 512s200.6 448 448 448 448-200.6 448-448S759.4 64 512 64zm193.5 301.7l-210.6 292a31.8 31.8 0 0 1-51.7 0L318.5 484.9c-3.8-5.3 0-12.7 6.5-12.7h46.9c10.3 0 19.9 4.9 25.9 13.3l71.2 98.8 157.7-218.9c6-8.4 15.7-13.3 25.9-13.3H699c6.5 0 10.3 7.4 6.5 12.6z"/></svg>',
    rank: '<svg viewBox="0 0 1024 1024" width="16" height="16" fill="currentColor"><path d="M909.3 506.3L781 378.1c-7.8-7.8-20.5-7.8-28.3 0-7.8 7.8-7.8 20.5 0 28.3l102.4 102.4H168.9l102.4-102.4c7.8-7.8 7.8-20.5 0-28.3-7.8-7.8-20.5-7.8-28.3 0L114.7 506.3c-7.8 7.8-7.8 20.5 0 28.3l128.3 128.3c3.9 3.9 9 5.9 14.1 5.9 5.1 0 10.3-2 14.2-5.9 7.8-7.8 7.8-20.5 0-28.3L169 532.3h686l-102.3 102.3c-7.8 7.8-7.8 20.5 0 28.3 3.9 3.9 9 5.9 14.1 5.9 5.1 0 10.3-2 14.2-5.9l128.3-128.3c7.8-7.8 7.8-20.5 0-28.3z"/></svg>'
  };

  // 样式：颜色沿用 Element Plus 同款配色并带兜底值，与多数管理端视觉一致；
  // 样式节点全局只注入一次（幂等）
  var STYLE_ID = 'jc-captcha-style';
  var STYLE_CSS = ''
    // 隔离宿主页面的全局过渡样式（如管理端常见的 * { transition: all 0.3s }）：
    // 拖拽期间拼图块每帧更新 transform，若被宿主过渡规则插值，会出现
    // 「滑块已到位、拼图还要 0.3s 动画才追上」的延迟跟手观感。
    // transition 不会被继承但全局 * 选择器会命中所有节点，故需在组件根上整体关闭；
    // 加载指示等动画走 @keyframes（animation），不受本规则影响。
    + '.jc-captcha,.jc-captcha *{transition:none!important}'
    + '.jc-captcha{width:320px;-webkit-user-select:none;user-select:none;font-family:inherit}'
    // touch-action:none 与滑轨手柄保持一致：阻止触摸设备上按住画布拖拽时
    // 浏览器接管为页面滚动手势（否则会立即触发 pointercancel 导致拖拽中断）
    + '.jc-captcha-canvas{position:relative;width:320px;height:160px;border-radius:8px;overflow:hidden;background:#f0f1f5;border:1px solid #e4e7ed;touch-action:none}'
    + '.jc-captcha-canvas.is-draggable{cursor:grab}'
    + '.jc-captcha-canvas.is-draggable:active{cursor:grabbing}'
    + '.jc-captcha-canvas img{position:absolute;top:0;left:0;display:block;pointer-events:none;-webkit-user-drag:none}'
    + '.jc-captcha-puzzle{opacity:0.9;filter:drop-shadow(0 2px 4px rgba(0,0,0,0.35));will-change:transform}'
    // 拖拽期间挂起 drop-shadow：带 filter 的元素位移无法走廉价合成路径，每帧强制重绘
    + '.jc-captcha-canvas.is-dragging .jc-captcha-puzzle{filter:none}'
    + '.jc-captcha-mask{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;gap:6px;background:rgba(255,255,255,0.6);font-size:13px;color:#909399;z-index:2}'
    + '.jc-captcha-mask.is-success{background:rgba(103,194,58,0.28);color:#67c23a;font-weight:500}'
    + '.jc-captcha-refresh{position:absolute;top:8px;right:8px;z-index:3;padding:5px;border-radius:6px;background:rgba(255,255,255,0.75);color:#606266;cursor:pointer;display:flex;align-items:center}'
    + '.jc-captcha-refresh:hover{color:#534ab7;background:rgba(255,255,255,0.95)}'
    + '.jc-captcha-track{position:relative;margin-top:10px;height:40px;border-radius:20px;background:#f0f2f5;border:1px solid #e4e7ed;overflow:hidden}'
    + '.jc-captcha-track.is-success{border-color:#b3e19d}'
    + '.jc-captcha-track.is-error{border-color:#fab6b6}'
    + '.jc-captcha-fill{position:absolute;top:0;left:0;width:100%;height:100%;background:#ebeafa;transform-origin:0 50%}'
    + '.jc-captcha-track.is-success .jc-captcha-fill{background:#e1f3d8}'
    + '.jc-captcha-track-text{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;font-size:13px;color:#909399}'
    + '.jc-captcha-handle{position:absolute;top:0;left:0;width:40px;height:38px;display:flex;align-items:center;justify-content:center;background:#fff;border:1px solid #dcdfe6;border-radius:20px;color:#606266;cursor:grab;touch-action:none;box-shadow:0 1px 3px rgba(0,0,0,0.12);will-change:transform}'
    + '.jc-captcha-handle:active{cursor:grabbing}'
    + '.jc-captcha-handle.is-success{color:#67c23a;border-color:#b3e19d;cursor:default}'
    + '.jc-captcha-error{margin-top:8px;font-size:12px;color:#f56c6c}'
    + '.jc-captcha-spinner{width:16px;height:16px;border:2px solid #c0c4cc;border-top-color:transparent;border-radius:50%;animation:jc-captcha-spin 0.8s linear infinite}'
    + '@keyframes jc-captcha-spin{to{transform:rotate(360deg)}}';

  // ensureStyle 幂等注入全局样式节点
  function ensureStyle() {
    if (global.document.getElementById(STYLE_ID)) return;
    var style = global.document.createElement('style');
    style.id = STYLE_ID;
    style.textContent = STYLE_CSS;
    global.document.head.appendChild(style);
  }

  // resolveBase 解析验证码接口的基路径
  // 优先级：options.apiBase > 脚本自身 URL 去掉 /captcha.js 后缀 > 空串（同源根路径）
  //
  // 参数：
  //   - options: 挂载选项
  //
  // 返回值：
  //   - string: 形如 "/api/system/auth" 的基路径（无尾斜杠）
  function resolveBase(options) {
    if (options.apiBase) {
      return options.apiBase.replace(/\/+$/, '');
    }
    if (SCRIPT_SRC) {
      return SCRIPT_SRC.replace(/\/captcha\.js(\?.*)?$/, '').replace(/\/+$/, '');
    }
    return '';
  }

  // defaultParse 默认响应解析：按 { code, message, data } 约定，code === 200 视为成功
  //
  // 参数：
  //   - body: 接口返回的 JSON 对象
  //
  // 返回值：
  //   - object: body.data
  // 异常：
  //   - Error: code 非 200 时抛出，message 取自响应
  function defaultParse(body) {
    if (body && body.code === 200) return body.data;
    throw new Error((body && body.message) || '请求失败');
  }

  // request 发起验证码接口请求
  //
  // 参数：
  //   - method: 'GET' 或 'POST'
  //   - url: 完整接口地址
  //   - payload: POST 请求体对象（GET 时为 null）
  //   - parse: 响应解析函数
  //
  // 返回值：
  //   - Promise<object>: 解析后的 data
  // 异常：
  //   - 网络失败或解析函数抛错时 Promise 进入 rejected
  function request(method, url, payload, parse) {
    var init = { method: method, headers: { 'Content-Type': 'application/json' } };
    if (payload) init.body = JSON.stringify(payload);
    return global.fetch(url, init).then(function (res) { return res.json(); }).then(parse || defaultParse);
  }

  /**
   * mount 在目标容器内挂载拼图验证码并自动加载第一张挑战图
   *
   * 参数：
   *   - target: 容器元素或 CSS 选择器
   *   - options: 挂载选项，支持：
   *       onVerified(ticket)   校验通过回调（必传业务入口）
   *       onError(message)     取图/校验失败回调（可选）
   *       apiBase(string)      接口基路径，默认按脚本 URL 推断（可选）
   *       parse(body)          响应解析函数（可选）
   *
   * 返回值：
   *   - object: 控制器 { reload, reset, destroy }，reload 重新取图，reset 语义同 reload，destroy 移除监听与 DOM
   */
  function mount(target, options) {
    options = options || {};
    ensureStyle();

    var root = typeof target === 'string' ? global.document.querySelector(target) : target;
    if (!root) throw new Error('jc-captcha: 未找到挂载目标容器');
    var base = resolveBase(options);
    var parse = options.parse || defaultParse;

    // DOM 结构：画布（底图 + 拼图块 + 遮罩 + 刷新）与滑轨（填充 + 文案 + 手柄）与错误提示
    root.classList.add('jc-captcha');
    root.innerHTML = ''
      + '<div class="jc-captcha-canvas">'
      + '  <img class="jc-captcha-bg" alt="验证码底图" draggable="false" />'
      + '  <img class="jc-captcha-puzzle" alt="拼图块" draggable="false" />'
      + '  <div class="jc-captcha-mask" style="display:none"></div>'
      + '  <div class="jc-captcha-refresh" title="换一张">' + ICONS.refresh + '</div>'
      + '</div>'
      + '<div class="jc-captcha-track">'
      + '  <div class="jc-captcha-fill"></div>'
      + '  <span class="jc-captcha-track-text"></span>'
      + '  <div class="jc-captcha-handle" role="slider" aria-label="拖动滑块完成拼图验证">' + ICONS.rank + '</div>'
      + '</div>'
      + '<div class="jc-captcha-error" style="display:none"></div>';

    var canvas = root.querySelector('.jc-captcha-canvas');
    var bgImg = root.querySelector('.jc-captcha-bg');
    var puzzleImg = root.querySelector('.jc-captcha-puzzle');
    var mask = root.querySelector('.jc-captcha-mask');
    var refreshBtn = root.querySelector('.jc-captcha-refresh');
    var track = root.querySelector('.jc-captcha-track');
    var fill = root.querySelector('.jc-captcha-fill');
    var trackText = root.querySelector('.jc-captcha-track-text');
    var handle = root.querySelector('.jc-captcha-handle');
    var errorEl = root.querySelector('.jc-captcha-error');

    // 状态机：loading 取图中 / idle 待拖拽 / verifying 校验中 / success 通过 / error 失败待重试
    var status = 'loading';
    var captchaId = '';
    var dragX = 0;
    var canvasWidth = 320;
    var puzzleWidth = 62;
    var trajectory = [];
    var removeDragListeners = null;
    // 挂起的渲染帧句柄：0 表示无待执行渲染（拖拽期间的 DOM 写入按帧合并）
    var rafId = 0;

    // maxDrag 可拖拽的最大水平距离 = 底图宽度 - 拼图块宽度
    function maxDrag() {
      return Math.max(canvasWidth - puzzleWidth, 0);
    }

    // renderPosition 将拼图块 / 滑轨手柄 / 填充条同步到当前 dragX 位置。
    // 全部走 transform（合成器路径，不触发布局重排），供高频拖拽与状态切换共用。
    // 填充条以 scaleX 缩放替代 width 写入（基准宽度 100%，缩放比 = (dragX+40)/画布宽）。
    // 使用示例：拖拽 move 中只更新 dragX，再经 rAF 合并后调用本函数渲染一帧。
    function renderPosition() {
      puzzleImg.style.transform = 'translateX(' + dragX + 'px)';
      handle.style.transform = 'translateX(' + dragX + 'px)';
      fill.style.transform = 'scaleX(' + ((dragX + 40) / canvasWidth) + ')';
    }

    // setStatus 切换状态并同步视觉表现
    //
    // 参数：
    //   - next: 目标状态
    function setStatus(next) {
      status = next;
      var texts = {
        loading: '验证码加载中...',
        idle: '按住滑块或直接拖动拼图完成验证',
        verifying: '正在校验...',
        error: '未通过，请重新拖动'
      };
      var showMask = next === 'loading' || next === 'success' || next === 'verifying';
      mask.style.display = showMask ? 'flex' : 'none';
      mask.classList.toggle('is-success', next === 'success');
      mask.innerHTML = next === 'loading'
        ? '<span class="jc-captcha-spinner"></span>'
        : (next === 'verifying' ? '<span class="jc-captcha-spinner"></span>'
          : (next === 'success' ? ICONS.check + '<span>验证通过</span>' : ''));
      refreshBtn.style.display = (bgImg.src && next !== 'loading' && next !== 'success') ? 'flex' : 'none';
      canvas.classList.toggle('is-draggable', next === 'idle');
      track.classList.toggle('is-success', next === 'success');
      track.classList.toggle('is-error', next === 'error');
      trackText.textContent = texts[next] || '';
      handle.classList.toggle('is-success', next === 'success');
      handle.innerHTML = next === 'success' ? ICONS.check : ICONS.rank;
      // 滑块手柄位置与拼图块位置保持同步（成功态前 endDrag 已把 dragX 置为 maxDrag）
      renderPosition();
    }

    // showError 显示错误提示并在 1.5s 后自动隐藏
    //
    // 参数：
    //   - message: 错误文案
    function showError(message) {
      errorEl.textContent = message;
      errorEl.style.display = 'block';
      global.setTimeout(function () { errorEl.style.display = 'none'; }, 1500);
      if (options.onError) options.onError(message);
    }

    // reload 加载一张新的拼图验证码挑战
    function reload() {
      setStatus('loading');
      dragX = 0;
      trajectory = [];
      request('GET', base + '/captcha', null, parse).then(function (data) {
        captchaId = data.captcha_id;
        canvasWidth = data.width || 320;
        canvas.style.width = canvasWidth + 'px';
        bgImg.src = data.background_image;
        puzzleImg.src = data.puzzle_image;
        puzzleImg.style.top = (data.puzzle_top || 0) + 'px';
        // 拼图块宽度优先取响应下发的 puzzle_width（同步精确，常量调整无需等图片解码）；
        // 旧响应缺该字段时回读自然宽度，仍不可用则退回内置兜底值
        puzzleWidth = data.puzzle_width || (puzzleImg.naturalWidth > 0 ? puzzleImg.naturalWidth : 62);
        setStatus('idle');
      }).catch(function (err) {
        setStatus('error');
        showError((err && err.message) || '验证码加载失败');
      });
    }

    // onPointerDown 开始拖拽：滑轨手柄与画布（直接按住拼图块）两个入口共用本逻辑
    // （Pointer Events 同时覆盖鼠标与触屏）
    // 监听器挂到 window：比 setPointerCapture 兼容性更好（iOS Safari 对 pointer capture 存在兼容问题）
    //
    // 参数：
    //   - e: 指针按下事件
    function onPointerDown(e) {
      if (status !== 'idle') return;
      // 标记拖拽中：期间挂起拼图块 drop-shadow，避免带 filter 的元素每帧重绘
      canvas.classList.add('is-dragging');
      var startX = e.clientX;
      var startY = e.clientY;
      var startTime = performance.now();
      var originX = dragX;

      // 轨迹起点：以按下时刻为时间零点，坐标相对按下位置
      trajectory = [{ t: 0, x: Math.round(originX), y: 0 }];

      // pushSample 记录一个轨迹采样点；超过上限时按半数抽稀（保留首尾）
      function pushSample(ev) {
        if (trajectory.length >= MAX_TRAJECTORY_POINTS) {
          trajectory = trajectory.filter(function (_, i) { return i % 2 === 0 || i === trajectory.length - 1; });
        }
        trajectory.push({
          t: Math.round(performance.now() - startTime),
          x: Math.round(dragX),
          y: Math.round(ev.clientY - startY)
        });
      }

      function onMove(ev) {
        dragX = Math.min(Math.max(originX + ev.clientX - startX, 0), maxDrag());
        pushSample(ev);
        // 高频 move 只更新数据：DOM 写入经 rAF 合并，一帧最多渲染一次，
        // 避免事件风暴下逐事件做重型样式/DOM 操作导致渲染积压（拼图延迟跟手）
        if (rafId) return;
        rafId = global.requestAnimationFrame(function () {
          rafId = 0;
          renderPosition();
        });
      }

      // endDrag 结束拖拽：松手（submit=true）发起服务端校验；
      // 系统手势打断（submit=false，如浏览器接管滚动/来电打断）视为未完成拖拽，直接归位
      function endDrag(submit) {
        removeDragListeners();
        removeDragListeners = null;
        // 收尾：取消挂起的渲染帧并恢复拼图块阴影（后续状态切换会自行渲染位置）
        if (rafId) {
          global.cancelAnimationFrame(rafId);
          rafId = 0;
        }
        canvas.classList.remove('is-dragging');

        // 误触（距离过短）或被系统手势打断：直接归位，不消耗校验次数
        if (!submit || dragX < MIN_DRAG_DISTANCE) {
          dragX = 0;
          setStatus('idle');
          return;
        }
        setStatus('verifying');
        // 移动端 DPR 换算会使 clientX 带小数，上送前取整保证服务端按整数像素校验；
        // 轨迹随请求上送，服务端据此做人类行为特征校验
        request('POST', base + '/captcha/verify', {
          captcha_id: captchaId,
          move_x: Math.round(dragX),
          trajectory: trajectory
        }, parse).then(function (data) {
          dragX = maxDrag();
          setStatus('success');
          // 成功态短暂停留后再触发回调：让用户可感知「验证通过」，也给自动化断言留出窗口
          global.setTimeout(function () {
            if (options.onVerified) options.onVerified(data.ticket, data.expires_in);
          }, 300);
        }).catch(function () {
          // 校验失败后服务端已作废该验证码，自动换图并归位
          setStatus('error');
          showError('拼图位置不正确，请重试');
          reload();
        });
      }

      // onUp 松开滑块：正常完成拖拽，发起服务端校验
      function onUp() { endDrag(true); }

      // onCancel 系统手势打断（touch-action 已阻止绝大多数场景，此处兜底）：
      // 不提交校验，直接归位，避免半截轨迹被服务端误判为脚本行为
      function onCancel() { endDrag(false); }

      // 监听器挂到 window：真实指针事件自目标元素冒泡可达，
      // 且比 setPointerCapture 兼容性更好（iOS Safari 对 pointer capture 存在兼容问题）
      global.addEventListener('pointermove', onMove);
      global.addEventListener('pointerup', onUp);
      global.addEventListener('pointercancel', onCancel);
      removeDragListeners = function () {
        global.removeEventListener('pointermove', onMove);
        global.removeEventListener('pointerup', onUp);
        global.removeEventListener('pointercancel', onCancel);
      };
    }

    // onPuzzleLoaded 拼图块图片加载完成后回读自然宽度（仅作兜底：
    // 正常情况下 reload 已从响应 puzzle_width 同步取到精确值）
    function onPuzzleLoaded() {
      if (puzzleImg.naturalWidth > 0) puzzleWidth = puzzleImg.naturalWidth;
    }

    canvas.addEventListener('pointerdown', onPointerDown);
    handle.addEventListener('pointerdown', onPointerDown);
    refreshBtn.addEventListener('click', function (e) { e.stopPropagation(); reload(); });
    puzzleImg.addEventListener('load', onPuzzleLoaded);

    reload();

    return {
      reload: reload,
      reset: reload,
      destroy: function () {
        if (removeDragListeners) removeDragListeners();
        if (rafId) {
          global.cancelAnimationFrame(rafId);
          rafId = 0;
        }
        canvas.removeEventListener('pointerdown', onPointerDown);
        handle.removeEventListener('pointerdown', onPointerDown);
        puzzleImg.removeEventListener('load', onPuzzleLoaded);
        root.innerHTML = '';
      }
    };
  }

  // 暴露全局入口：window.PuzzleCaptcha.mount
  // （注意：本文件必须经 <script src> 标签加载——接口地址推断依赖加载阶段的
  // document.currentScript，动态 import / 运行时 eval 均拿不到 currentScript；
  // SPA 工程的引导片段见 README「SPA / 前端工程集成」）
  global.PuzzleCaptcha = { mount: mount };
})(typeof window !== 'undefined' ? window : this);
