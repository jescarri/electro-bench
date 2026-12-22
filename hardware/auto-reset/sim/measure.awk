# Reads one simulated corner (its .name, then ngspice's .dat) and prints "<check> <value> <corner>" lines for report.awk.
# kind: r = a reset sequence, s = a static state of the lines, l = a serial line with one side off.
FNR == 1 && NR == 1 { a = $1; b = $2; name = $3; if (kind == "l") name = $1; next }
kind == "l" { print "N4", abs($2) * 1000, name; next }
kind == "s" {
	# a = DTR, b = RTS. wrdata repeats the scale column before each value.
	en = $2; io0 = $4
	if (b && !a) print "R1-en-low", en, name; else print "R1-en-high", en, name
	if (a && !b) print "R1-io0-low", io0, name; else print "R1-io0-high", io0, name
	print "N3", max(abs($6), abs($8)) * 1000, name
	next
}
{ n++; t[n] = $1 * 1000; en_[n] = $2; io_[n] = $3 }
END {
	if (kind != "r") exit
	go = b; name = a "," name
	# During the reset: from 5 ms after it starts, when C5 is empty, to the release of RTS. "held" is the level at 100 ms, before DTR moves.
	for (i = 1; i <= n && t[i] <= go; i++) {
		if (t[i] > 10 && en_[i] > worst) worst = en_[i]
		if (t[i] <= 100) held = en_[i]
	}
	print "N1", worst, name
	if (held > 0.6) { print "R2-min", 0, name ",EN-not-low"; print "N2", 9, name ",EN-not-low"; exit }
	# The hold ends when EN passes 0.6 V, the highest level the ESP32 still takes as reset. It is 0 when EN is up before RTS is released.
	# EN starts to rise at 50 mV over the level it was held at.
	for (i = 1; i <= n; i++) {
		if (t[i] <= 100) continue
		if (!start && en_[i] > held + 0.05) start = t[i]
		if (!off && en_[i] > 0.6) off = cross(i, 0.6)
		if (!up && en_[i] > 2.5) up = cross(i, 2.5)
	}
	if (!up || !off) { print "R2-min", 0, name ",EN-never-rose"; print "N2", 9, name ",EN-never-rose"; exit }
	hold = off > go ? off - go : 0
	print "R2-min", hold, name
	print "R2-max", hold, name
	if (a == "jig-firmware") exit
	low = 0
	for (i = 1; i <= n; i++) if (t[i] >= start - 0.05 && t[i] <= up + 1 && io_[i] > low) low = io_[i]
	print "N2", low, name
}
function cross(i, v) { return t[i-1] + (t[i] - t[i-1]) * (v - en_[i-1]) / (en_[i] - en_[i-1]) }
function abs(x) { return x < 0 ? -x : x }
function max(x, y) { return x > y ? x : y }
