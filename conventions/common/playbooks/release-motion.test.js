// Run explicitly on this reviewed example only. Catalog access never runs JS.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const file = path.join(__dirname, 'release-motion.html');
assert.ok(fs.existsSync(file), 'standalone release-motion demo must exist');
const html = fs.readFileSync(file, 'utf8');
assert.doesNotMatch(html, /\b(?:src|href)=|\b(?:fetch|WebSocket|XMLHttpRequest)\(/);
const context = vm.createContext({});
const model = html.match(/<script id="model">([\s\S]+?)<\/script>/);
assert.ok(model, 'the demo must expose a pure motion model');
vm.runInContext(model[1], context);
const Motion = vm.runInContext('Motion', context);

for (const duration of [120, 360, 800]) {
  for (const [start, delta, target] of [[20, 30, 100], [80, -30, 0]]) {
    const m = new Motion(start);
    m.drag(delta, 1);
    const dragged = start + delta;
    assert.equal(m.position, dragged, 'release mode preserves 1:1 drag');
    m.release(target, duration, true);
    let distance = Infinity;
    for (let t = 0; t <= duration; t += duration / 10) {
      const before = m.position;
      m.frame(t);
      const step = Math.abs(m.position - before);
      assert.ok(m.position >= 0 && m.position <= 100);
      if (t > 0) {
        assert.ok(step > 0 && step < distance, 'strictly decreasing steps without reversal');
        assert.ok(Math.sign(m.position - before) === Math.sign(target - dragged));
        distance = step;
      }
    }
    assert.equal(m.position, target);
    m.frame(duration + 1);
    assert.equal(m.position, target, 'stays at endpoint');
  }
}
const m = new Motion(20);
m.drag(30, 0.5);
assert.equal(m.position, 35, 'drag resistance differs from release easing');
m.release(100, 400, false);
m.frame(200);
assert.equal(m.position, 67.5, 'linear baseline');
m.interrupt();
m.frame(400);
assert.equal(m.position, 67.5, 'no stale completion after interruption');
m.release(100, 400, true);
m.frame(200);
const before = m.position;
assert.ok(before > 83.75, 'ease-out advances further than linear at halfway');
m.drag(-5, 1);
m.frame(400);
assert.equal(m.position, before - 5, 'new drag interrupts easing');
console.log('PASS release-motion model: mapping, easing, direction, bounds, endpoint, interruption');
