(() => {
  "use strict";
  const canvas = document.getElementById("signal");
  const ctx = canvas.getContext("2d");
  if (!ctx) return;
  const bounds = canvas.parentElement;
  const reduce = matchMedia("(prefers-reduced-motion: reduce)");
  const { sin, cos, PI } = Math;
  const TAU = 2 * PI;
  let seed = 357;
  function random() {
    seed = (seed * 16807) % 2147483647;
    return seed / 2147483647;
  }
  function line(x, y, toX, toY, color, alpha, width) {
    ctx.globalAlpha = alpha;
    ctx.strokeStyle = color;
    ctx.lineWidth = width;
    ctx.beginPath();
    ctx.moveTo(x, y);
    ctx.lineTo(toX, toY);
    ctx.stroke();
  }
  function point(x, y, r, color, alpha = 1) {
    ctx.fillStyle = color;
    ctx.globalAlpha = alpha;
    ctx.beginPath();
    ctx.arc(x, y, r, 0, TAU);
    ctx.fill();
  }

  // Fold lines traced from the studio mark, in the mark's own coordinates.
  const vertices = [
    [140, 199],
    [332, 79],
    [472, 161],
    [348, 271],
    [266, 330],
    [332, 354],
    [446, 481],
    [371, 511],
    [266, 408],
    [266, 550],
    [141, 468],
    [265, 378],
    [160, 208],
  ];
  const facets = [
    [0, 1, 2, 4, 0.12],
    [0, 2, 12, 4, 0.1],
    [2, 3, 12, 5, 0.34],
    [2, 3, 5, 4, 0.21],
    [3, 5, 4, 3, 0.13],
    [4, 11, 5, 2, 0.18],
    [11, 5, 8, 2, 0.35],
    [5, 6, 8, 4, 0.2],
    [6, 7, 8, 4, 0.31],
    [0, 10, 11, 6, 0.15],
    [10, 9, 11, 4, 0.34],
    [0, 11, 12, 2, 0.21],
  ];
  // Jitter internal mesh nodes only, leaving every fold line straight.
  const mesh = facets.map(([a, b, c, n, shade]) => {
    const [A, B, C] = [a, b, c].map((i) => vertices[i]);
    const nodes = [],
      edges = [];
    const rows = [];
    for (let i = 0; i <= n; i++) {
      const row = [];
      rows.push(row);
      for (let j = 0; j <= n - i; j++) {
        const inner = i && j && i + j < n;
        const u = (i + (inner ? random() * 0.56 - 0.28 : 0)) / n;
        const v = (j + (inner ? random() * 0.54 - 0.27 : 0)) / n;
        const xy = A.map((k, d) => k * (1 - u - v) + u * B[d] + v * C[d]);
        nodes.push([...xy, 1 + random() * 1.25, 0.5 + random() * 0.5]);
        row.push(xy);
        if (j) edges.push([...xy, ...row[j - 1]]);
        if (i)
          edges.push(
            [...xy, ...rows[i - 1][j]],
            [...xy, ...rows[i - 1][j + 1]],
          );
      }
    }
    return { nodes, edges, shade, A, B, C };
  });
  let w, h, pixel, ink, paper, yellow, subtle;
  let visible = false,
    raf = 0,
    elapsed = 0,
    last = 0,
    until = 0,
    focus = 0.5,
    cursor = 0.5;
  const streams = Array.from({ length: 6 }, (_, i) => ({
    grain: Array.from({ length: i ? 53 : 180 }, () => [
      random(),
      random() - 0.5,
      random() * 0.98 + 0.3,
      random(),
    ]),
    dots: Array.from({ length: i ? 4 : 11 }, (_, j) => [
      (j + 0.2 + random() * 0.66) / (i ? 4 : 11),
      random() * 1.6 + 1.25,
    ]),
  }));
  const posters = [...bounds.querySelectorAll(".still")];
  const photoPoints = [];
  function resize() {
    w = canvas.clientWidth;
    h = canvas.clientHeight;
    pixel = Math.min(window.devicePixelRatio || 1, 2);
    canvas.width = Math.round(w * pixel);
    canvas.height = Math.round(h * pixel);
    ctx.setTransform(pixel, 0, 0, pixel, 0, 0);
    const style = getComputedStyle(bounds);
    [ink, paper, yellow, subtle] = [
      "--ink",
      "--paper",
      "--yellow",
      "--edge",
    ].map((k) => style.getPropertyValue(k));
    photoPoints.length = 0;
    for (const el of posters) {
      const style = getComputedStyle(el);
      photoPoints.push([parseFloat(style.left), parseFloat(style.top)]);
    }
    draw(reduce.matches ? 0 : elapsed);
    wake();
  }
  function draw(t) {
    ctx.clearRect(0, 0, w, h);
    const cx = w * 0.5,
      cy = h * 0.49;
    const size = Math.min(h * 0.57, w * 0.255) / 470;
    const x0 = cx - 301 * size,
      y0 = cy - 312 * size;
    const xLeft = x0 + 140 * size;
    const anchors = [0, 10, 2, 5, 6].map((i) => [
      x0 + vertices[i][0] * size,
      y0 + vertices[i][1] * size,
    ]);
    const grid = Math.max(25, Math.round(h / 7));
    for (let j = -8; j <= 8; j++) {
      for (let k = -3; k <= 3; k++) {
        const strength = 0.31 * (1 - Math.abs(j) / 9) * (1 - Math.abs(k) / 4);
        point(cx + j * grid, cy + k * grid, 0.95, subtle, strength);
      }
    }
    const movement = reduce.matches ? 0 : 1;
    const gathering = movement * Math.pow(Math.max(0, 1 - t / 0.9), 2);
    const small = w < 540;
    const swing = small ? 0.045 : 0.07;
    const wave = (i, u, spread) => {
      const a = sin(u * PI);
      const bend = (cursor - 0.5) * a * movement;
      if (i === 0) {
        const y =
          cy +
          h *
            (0.1 * sin(u * TAU) +
              0.075 * cos(u * PI * 3.5 + t * 0.52) * a +
              spread *
                (1 - u * u * 0.74) *
                (0.053 +
                  (0.2 + 0.105 * cos(u * PI * 2.7 - t * 0.28)) *
                    cos(u * PI * 2.2 + 0.1)) +
              0.13 * bend);
        return y;
      }
      const left = i < 3;
      const y = photoPoints[i - 1][1];
      const rise = left ? 1 - u : u;
      const joint = anchors[i - 1][1];
      return (
        joint +
        (y - joint) * rise * rise * (3 - 2 * rise) +
        h *
          a *
          (swing * sin(u * TAU + i * 1.54 + t * 0.42) +
            spread * 0.072 * cos(u * PI * 1.6 + i + t * 0.28) +
            bend * 0.12)
      );
    };
    function trace(i, a, b, lanes) {
      const n = Math.max(35, Math.ceil(Math.abs(b - a) / 6));
      for (let k = -lanes; k <= lanes; k++) {
        const variant = k / lanes;
        ctx.beginPath();
        for (let j = 0; j <= n; j++) {
          const u = j / n;
          ctx.lineTo(a + (b - a) * u, wave(i, u, variant));
        }
        ctx.strokeStyle = ink;
        ctx.globalAlpha =
          k === 0 ? (i === 0 ? 0.64 : 0.54) : i === 0 ? 0.15 : 0.09;
        ctx.lineWidth = k === 0 ? 1.13 : 0.66;
        ctx.stroke();
      }
      const { grain, dots } = streams[i];
      for (const [u, d, r, alpha] of grain) {
        const s = wave(i, u, d * 1.8) + d * h * (0.16 + 0.15 * sin(u * PI));
        point(a + (b - a) * u, s, r, ink, 0.05 + 0.32 * alpha);
      }
      for (const [u, r] of dots) {
        point(a + (b - a) * u, wave(i, u, 0), r, ink, 0.86);
      }
      const pulse = (t * 0.114 + i * 0.23) % 1;
      const px = a + (b - a) * pulse,
        py = wave(i, pulse, 0);
      const r = small ? 2.25 : 3.25;
      point(px, py, r * 2, yellow, 0.2);
      point(px, py, r + 0.4, paper);
      point(px, py, r, yellow);
    }
    trace(0, 0, xLeft, small ? 9 : 16);
    photoPoints.forEach(([x], i) => {
      if (i < 2) trace(i + 1, x, anchors[i][0], 3);
      else trace(i + 1, anchors[i][0], x, 4);
    });

    ctx.save();
    ctx.translate(x0, y0);
    ctx.scale(size, size);
    for (const { A, B, C, nodes, edges, shade } of mesh) {
      ctx.beginPath();
      ctx.moveTo(...A);
      ctx.lineTo(...B);
      ctx.lineTo(...C);
      ctx.closePath();
      ctx.globalAlpha = 1;
      ctx.fillStyle = paper;
      ctx.fill();
      ctx.globalAlpha = shade * 0.51;
      ctx.fillStyle = ink;
      ctx.fill();
      ctx.globalAlpha = 0.7;
      ctx.lineWidth = 1.7;
      ctx.strokeStyle = ink;
      ctx.stroke();
      for (const edge of edges)
        line(...edge, ink, 0.47 * (1 - gathering), 1.35);
      for (const [x, y, r, alpha] of nodes) {
        // Sweep the particles into the mark along the incoming curves.
        const dx = (gathering * r * w * 0.19) / size;
        const dy = gathering * (y - 320 + 90 * sin(x * 0.01));
        point(x - dx, y - dy, r + 1.4, ink, alpha);
      }
    }
    vertices.forEach(([x, y], j) => {
      point(x, y, 6.6, paper);
      point(x, y, 6.3, [1, 3, 7].includes(j) ? yellow : ink);
    });
    ctx.restore();
    ctx.globalAlpha = 1;
  }

  function tick(now) {
    raf = 0;
    if (!visible) return;
    if (now - last > 32 || reduce.matches || now >= until) {
      // Keep the same phase after the scene goes off screen or idles.
      elapsed += Math.min(now - last, 64) / 1000;
      last = now;
      cursor += (focus - cursor) * 0.1;
      draw(reduce.matches ? 0 : elapsed);
    }
    if (!reduce.matches && now < until) raf = requestAnimationFrame(tick);
  }
  function wake() {
    until = performance.now() + 4800;
    if (visible && !raf) raf = requestAnimationFrame(tick);
  }
  new ResizeObserver(resize).observe(bounds);
  new MutationObserver(resize).observe(document.documentElement, {
    attributes: true,
    attributeFilter: ["class"],
  });
  new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting;
    if (visible) resize();
  }).observe(bounds);
  reduce.addEventListener("change", wake);
  bounds.addEventListener("pointermove", (event) => {
    if (reduce.matches) return;
    focus = (event.clientY - bounds.getBoundingClientRect().top) / h;
    wake();
  });
  bounds.addEventListener("pointerleave", () => {
    focus = 0.5;
    wake();
  });
})();
