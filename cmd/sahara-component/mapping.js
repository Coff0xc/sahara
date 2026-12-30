'use strict';
const model = review.Mapping;
const frames = review.Frames;
const get = id => document.getElementById(id);
const make = (tag, text, cls) => {
  const el = document.createElement(tag);
  if (text !== undefined) el.textContent = text;
  if (cls) el.className = cls;
  return el;
};
const palette = get('palette');
const colors = {teal:'青绿', cobalt:'钴蓝', ochre:'赭黄', slate:'石板灰', plum:'梅紫', forest:'森林绿', brick:'砖红', indigo:'靛蓝'};
for (const [value, caption] of Object.entries(colors)) palette.add(new Option(caption,value));
get('resource').textContent = model.Resource;
const trail = [0];
const groups = [];
const captions = model.Captions;
function choose(name, options, initial) {
  const select = make('select');
  select.setAttribute('aria-label', name);
  for (const [key,label] of options) select.add(new Option(label,key));
  select.value = initial;
  select.addEventListener('change', paint);
  return select;
}
for (const [index, source] of model.Groups.entries()) {
  const group = make('article');
  const header = make('div',undefined,'line');
  const name = (index+1)+'　'+source.Type;
  const region = choose(name+'区域',[['detail','详情'],['card','列表卡片'],['omit','不导入']],source.Region);
  const layout = choose(name+'布局',Object.entries({stack:'纵排',row:'横排',grid2:'双栏',grid3:'三栏',grid4:'四栏',split:'左宽',side:'右宽'}),source.Layout.kind);
  header.append(make('strong',name),region,layout);
  group.append(header);
  const slots = source.Slots.map((item,i) => {
    const action = item.Slot.startsWith('a');
    const choices = (action ? model.Actions : model.Fields).map(key=>[key,captions[key]+' · '+key]);
    const line = make('label',undefined,'binding');
    const caption = make('span',item.Position+' · '+(action?'动作':'字段'));
    const note = make('small',item.Reason);
    caption.append(note);
    const select = choose(name+' '+item.Position,[['','请选择'],['-','忽略此位置'],...choices],item.Binding);
    select.dataset.slot = item.Slot;
    line.append(caption,select);
    group.append(line);
    return {line,select,item,note,leaf:source.Layout.children[i]};
  });
  get('groups').append(group);
  groups.push({source,region,layout,slots});
}
let output;
function paint() {
  const frame = frames[trail.at(-1)];
  const view = {version:1, authorized:true, synthetic:true, resource:model.Resource,
    palette:palette.value,density:'normal',radius:'soft',bindings:{},layout:{kind:'stack',children:[]}};
  let pending=0, bound=0;
  for (const {source,region,layout,slots} of groups) {
    const omit = region.value==='omit';
    layout.disabled=omit;
    const group = {...source.Layout,kind:layout.value,children:[]};
    for (const {line,select,item,note,leaf} of slots) {
      const key=select.value;
      select.disabled=omit;
      line.classList.toggle('pending',!omit && !key);
      note.textContent=key===item.Binding?item.Reason:key==='-'?'已忽略':key?'已手动修正':'请指定或忽略';
      if (omit || key==='-') continue;
      if (!key) { pending++; continue; }
      view.bindings[item.Slot]=key;
      group.children.push(leaf);
      bound++;
    }
    if (!group.children.length) continue;
    if (region.value==='card') view.card ??= {kind:'stack',children:[]};
    (region.value==='card'?view.card:view.layout).children.push(group);
  }
  function hasField(root) {
    return root.children.some(group=>group.children.some(item=>item.kind!=='action'));
  }
  output=JSON.stringify(view,null,2)+'\n';
  const problem = pending ? pending+' 处待校对' : !hasField(view.layout) ? '请为详情保留一个字段' :
    view.card&&!hasField(view.card) ? '请为卡片保留一个字段' :
    new TextEncoder().encode(output).length>16384 ? '超出容量，请精简布局' : '';
  get('status').textContent=problem || '已绑定 '+bound+' 个位置';
  get('save').disabled=Boolean(problem);
  get('package').hidden=Boolean(problem);
  get('json').textContent=problem?'':output;
  const samples=get('samples');
  samples.replaceChildren();
  for (const [region,root,title] of [['card',view.card,'列表卡片'],['detail',view.layout,'详情']]) {
    if (!root?.children.length) continue;
    const t=get(region==='card'?'atomic-card':'atomic-view');
    t.dataset.actions=model.ActionLabels;
    const section=make('section',undefined,'av-card av-'+view.palette+' av-normal av-soft');
    const stack=make('div',undefined,'av-stack');
    section.append(make('strong','模拟业务 · 虚构数据','av-mark'),stack);
    for (const group of root.children) {
      const el=make('div',undefined,'av-'+group.kind);
      for (const [name,prefix] of [['gap','av-g'],['padding','av-p'],['radius','av-r']]) {
        if (group[name]!==undefined) el.classList.add(prefix+group[name]);
      }
      for (const leaf of group.children) {
        const key=view.bindings[leaf.slot];
        if (leaf.kind==='action') {
          const button=make('button',captions[key],'av-action');
          button.type='button';
          button.dataset.atomAction=key;
          el.append(button);
        } else {
          const cell=make('div',undefined,'av-'+leaf.kind);
          const b=make('b');
          b.dataset.atomField=key;
          cell.append(make('span',captions[key]),b);
          el.append(cell);
        }
      }
      stack.append(el);
    }
    t.content.replaceChildren(section);
    samples.append(make('small',title));
    appendAtomicView(samples,frame.record,advance,region);
  }
  for (const button of samples.querySelectorAll('[data-atom-action]')) {
    button.disabled=!Object.hasOwn(frame.next,button.dataset.atomAction);
  }
  function advance(row,action) {
    if (row===frame.record && Object.hasOwn(frame.next,action)) {
      trail.push(frame.next[action]);
      paint();
    }
  }
  get('step').textContent='演练记录 · 版本 '+frame.record.revision+' · '+frame.record.state;
  get('back').disabled=trail.length===1;
  get('actions').replaceChildren();
  for (const [action,index] of Object.entries(frame.next)) {
    const cmd=frames[index].command;
    const args=Object.entries(cmd.fields||{}).map(([k,v])=>(captions['fields.'+k]||k)+' '+v);
    if (cmd.quantity) args.push('数量 '+cmd.quantity);
    const button=make('button',[captions[action]||action,...args].join(' · '));
    button.onclick=()=>advance(frame.record,action);
    get('actions').append(button);
  }
  if (!get('actions').childElementCount) get('actions').textContent='当前演练分支已结束。';
}
function reset() {
  trail.length=1;
  palette.value=model.Palette;
  for (const {source,region,layout,slots} of groups) {
    region.value=source.Region;
    layout.value=source.Layout.kind;
    for (const slot of slots) slot.select.value=slot.item.Binding;
  }
  paint();
}
get('back').onclick=()=>{if(trail.length>1) trail.pop();paint()};
get('reset').onclick=reset;
palette.onchange=paint;
get('save').onclick=()=>{
  paint();
  if (get('save').disabled) return;
  const a=make('a');
  a.href=URL.createObjectURL(new Blob([output],{type:'application/json'}));
  a.download=model.Resource+'.json';
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(()=>URL.revokeObjectURL(a.href),30000);
};
reset();
