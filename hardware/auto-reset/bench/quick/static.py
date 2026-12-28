r=[l.split() for l in open("static.txt")]
exp=[("neither",(1,1,1,1)),("RTS low",(0,1,1,0)),("both low",(1,1,0,0)),("DTR low",(1,0,0,1))]
ok=len(r)==4
for a,(n,e) in zip(r,exp):
    g="null" not in a and all(float(v)>2.5 if x else float(v)<l for v,x,l in zip(a,e,(.6,.8,.5,.5))); ok&=g; print("PASS" if g else "FAIL",n,a)
raise SystemExit(not ok)
