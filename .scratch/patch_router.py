p = '/home/freedom/Desktop/my-projects/Paysplit-app/internal/httpapi/router.go'
s = open(p).read()
old = '\tsplitrules *splitrules.Store\n'
assert old in s, 'anchor missing'
new = old + '\t// splitexecutions runs the Split Engine against confirmed Salary\n\t// Payments (issue 11).\n\tsplitexecutions *splitexecutions.Store\n'
s = s.replace(old, new, 1)
open(p, 'w').write(s)
print('ok')