"use strict";

// One rounded cell, drawn locally. Cache the material once and animate the
// composited layer so a long-running console never needs a render loop.
(() => {
  const crystal = $("cell"), motion = $("motion"), workspace = $("workspace");
  const reduce = matchMedia("(prefers-reduced-motion: reduce)");
  let paused = reduce.matches, frame, target, last;

  function cast(canvas) {
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    const n = canvas.width = canvas.height = innerWidth < 720 ? 512 : 960;
    const pixels = ctx.createImageData(n,n);
    const {abs,min,max,sqrt,sin,cos,atan2,round,PI} = Math;
    const colors = [[246,69,51],[255,171,13],[255,220,67],[95,236,142],
      [12,193,146],[31,145,255],[45,94,251],[91,132,255],[239,63,79],[246,69,51]];
    const sat = v => min(1,max(0,v));
    const band = (v,w) => 1/(1+v*v*w*w);
    const sector = PI/3;
    for (let j=0;j<n;j++) for (let i=0;i<n;i++) {
      // Fold into a 60 degree wedge. The nearest point lies on a face
      // or its fillet, and the signed distance gives the lens curvature.
      const u = 2*i/n-1, v = 2*j/n-1;
      const x = (u*.957-v*.29)*1.08, y = (u*.29+v*.957)*.98;
      const a = atan2(y,x), angle = round(a/sector)*sector;
      const c = cos(angle), s = sin(angle);
      const dx=x*c+y*s-.283, dy=max(0,abs(y*c-x*s)-.1634);
      const d=(sqrt(max(0,dx)**2+dy*dy)+min(0,dx)-.308)/.247;
      if (abs(d)>=1) continue;
      const normal = angle + Math.sign(y*c-x*s)*atan2(dy,max(0,dx));
      const z=sqrt(1-d*d), h=cos(normal+1.94), t=sin(normal+.3);
      const ref=d*(.87+z*.13)+.11*h+.05*sin(4*a);
      const f=(a+PI*2+.7+.17*d+.2*sin(3*a+d*2)+.045*sin(14*ref))%(PI*2)*9/(2*PI);
      const k=Math.floor(f), mix=f-k;
      const tone=mix*mix*(3-2*mix);
      const core=.13+.92*band(ref-.23*t,1.95)+.28*h*d;
      const cut=1-.84*band(ref+.64,8)-.45*band(ref-.71,9);
      const shine=band(d+.89-.04*t,63)*.67+band(d-.955,72)*.98+
        band(d-.82+.06*h,50)*(.28+.26*h)+band(d+.99,150)*1.1+
        band(ref-.43*sin(3*a)-.36,16)*(.31+.3*h)+band(d*h-.58,6)*.22;
      const flare=band(sin(3*a+.4+.9*d),7)*(.19+.26*d*d);
      const ptr=(i+j*n)*4;
      for(let q=0;q<3;q++){
        const primary=colors[k][q]*(1-tone)+colors[k+1][q]*tone;
        const edge=band(ref+.74+(q-1)*.046,19)+band(ref-.85+(q-1)*.035,24);
        pixels.data[ptr+q]=primary*(core*cut+edge*.72)+(shine+flare)*245+6;
      }
      pixels.data[ptr+3]=255*sat((1-abs(d))*n*.14);
    }
    ctx.putImageData(pixels,0,0);
    const stamp = $("cell-mini");
    stamp.getContext("2d")?.drawImage(canvas,0,0,stamp.width,stamp.height);
  }

  function positionMotion() {
    if (workspace.hidden) $("login").before(motion);
    else document.querySelector(".account-tools").prepend(motion);
  }
  new MutationObserver(positionMotion).observe(workspace,{attributeFilter:["hidden"]});
  positionMotion();
  function resetShine() {
    document.documentElement.style.removeProperty("--tilt");
    last?.style.removeProperty("--glint");
    last=null;
    target=null;
  }
  function syncMotion() {
    document.documentElement.classList.toggle("motion-off",paused);
    const title=paused ? "播放背景动效" : "暂停背景动效";
    motion.title=title;
    motion.setAttribute("aria-label",title);
    motion.querySelector("path").setAttribute("d",paused ? "M5 4L16 10 5 16Z" : "M6 4v12M14 4v12");
    if (paused) resetShine();
  }
  function shine() {
    frame=0;
    if (!target || paused || document.hidden) return;
    const {x,y,lens}=target;
    document.documentElement.style.setProperty("--tilt","rotateY("+((x/innerWidth-.5)*30)+"deg) rotateX("+((.5-y/innerHeight)*24)+"deg)");
    if (last && last!==lens) last.style.removeProperty("--glint");
    if (lens) {
      const box=lens.getBoundingClientRect();
      lens.style.setProperty("--glint",(x-box.left)+"px "+(y-box.top)+"px");
    }
    last=lens;
  }
  document.addEventListener("pointermove",e=>{
    if (paused || !e.isPrimary) return;
    target={x:e.clientX,y:e.clientY,lens:e.target.closest(".glass,.panel,dialog")};
    if (!frame) frame=requestAnimationFrame(shine);
  },{passive:true});
  document.documentElement.addEventListener("pointerleave",resetShine);
  motion.onclick=()=>{paused=!paused; syncMotion();};
  reduce.onchange=()=>{paused=reduce.matches;syncMotion();};
  syncMotion();
  cast(crystal);
})();
