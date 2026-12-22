# Keeps the worst value of each check, compares it with its limit from the spec, and prints one line per check.
function check(id, sense, limit, unit, text) { order[++n] = id; s[id] = sense; l[id] = limit; u[id] = unit; d[id] = text }
BEGIN {
	check("R1-en-low", "<", 0.6, "V", "EN with RTS alone asserted")
	check("R1-en-high", ">", 2.475, "V", "EN in the other three states")
	check("R1-io0-low", "<", 0.8, "V", "IO0 with DTR alone asserted")
	check("R1-io0-high", ">", 2.475, "V", "IO0 in the other three states")
	check("R2-min", ">=", 1, "ms", "shortest hold of EN after RTS is released")
	check("R2-max", "<=", 25, "ms", "longest hold of EN after RTS is released")
	check("N1", "<", 0.6, "V", "EN during a reset")
	check("N2", "<", 0.8, "V", "IO0 from EN passing 0.6 V to 1 ms after EN passes 2.5 V")
	check("N3", "<=", 2, "mA", "steady current of an adapter pin")
	check("N4", "<=", 4, "mA", "current in a serial line with one side off")
}
{
	seen[$1]++
	if (seen[$1] == 1 || (s[$1] ~ /</ ? $2 > w[$1] : $2 < w[$1])) { w[$1] = $2; at[$1] = $3 }
}
END {
	for (i = 1; i <= n; i++) {
		id = order[i]
		ok = seen[id] && (s[id] == "<" ? w[id] < l[id] : s[id] == "<=" ? w[id] <= l[id] : s[id] == ">" ? w[id] > l[id] : w[id] >= l[id])
		if (!ok) bad = 1
		printf "%-4s  %-11s  %7.3f %-2s  limit %-2s %-5s  %s; %d corners, worst: %s\n",
			ok ? "ok" : "FAIL", id, w[id], u[id], s[id], l[id], d[id], seen[id], seen[id] ? at[id] : "none measured"
	}
	exit bad
}
