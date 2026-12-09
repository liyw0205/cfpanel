const bindingPattern = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/
const classPattern = /^[A-Za-z_$][A-Za-z0-9_$]{0,127}$/

export function validateWorkerDurableObjectClasses(rows, reserved = [], bindingCount = reserved.length, reservedClasses = [], exportsCount = 0) {
  if (rows.length + bindingCount > 100) return 'Worker 绑定总数不能超过 100'
  if (rows.length + exportsCount > 100) return 'Worker 导出声明总数不能超过 100'
  const names = new Set(reserved), classes = new Set(reservedClasses)
  for (const row of rows) {
    const name = row.name.trim(), className = row.className.trim()
    if (bindingPattern.exec(name)?.[0] !== name) return '请填写有效的 DO 绑定名称'
    if (classPattern.exec(className)?.[0] !== className) return 'DO 类名需为最多 128 个字符的 ASCII 标识符，可包含 $'
    if (names.has(name)) return 'DO 绑定名称重复或与其他配置冲突'
    if (classes.has(className)) return 'DO 类名重复或与当前声明冲突'
    names.add(name); classes.add(className)
  }
  return ''
}

export function workerDurableObjectClasses(rows) {
  return rows.map(row => ({ name: row.name.trim(), className: row.className.trim() }))
}
