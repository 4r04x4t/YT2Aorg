# YT2Aorg a Google Colabon

[In English](README.md)

Ebben a mappában minden megvan ahhoz, hogy kisebb videólistákat archiváljon az archive.org-on egy olyan
számítógéppel, amelyet a Google ad kölcsön. Nem kell hozzá a YT2Aorg kiadott változata.

| Fájl | Mi ez |
|---|---|
| `YT2Aorg.hu.ipynb`, `YT2Aorg.ipynb` | A jegyzetfüzet magyarul és angolul. Elég az egyik |
| `yt2aorg-linux-amd64` | A program |
| `yt2aorg-linux-amd64.sha256` | Az ellenőrző összege. Az e mappában lévő jegyzetfüzetek már ismerik |

## Az első alkalommal

1. Nyissa meg a <https://colab.research.google.com> oldalt, válassza a *Fájl > Notebook feltöltése* (*File > Upload
   notebook*) menüpontot, és töltse fel a `YT2Aorg.hu.ipynb` fájlt.
2. Nyissa meg a <https://archive.org/account/s3.php> oldalt. A Colabban kattintson a bal oldalon a kulcs jelre (*Secrets*).
   Vegye fel az `IA_ACCESS_KEY_ID` és az `IA_SECRET_ACCESS_KEY` titkot a két kulcsával, és mindkettőnél kapcsolja be a
   jegyzetfüzet hozzáférését (*Notebook access*). Soha ne írjon kulcsot cellába vagy űrlapba.
3. Kattintson a bal oldalon a mappa jelre, és húzza a `yt2aorg-linux-amd64` fájlt a fájlok közé. Várja meg, amíg alul
   eltűnik a feltöltést jelző kör.
4. Futtassa az 1. lépést. Ez összeveti a programot az ellenőrző összegével, és telepíti, ami kell hozzá. Ha a 3. pontot
   kihagyta, kérni fogja a fájlt.
5. Folytassa a lépésekkel úgy, ahogy a jegyzetfüzet írja. A 4. lépés próbafutással kezdődik, amely semmit sem tölt fel.

Egy új munkamenetnek újra kell a program. Hogy ne kelljen mindig feltöltenie, tegye a `yt2aorg-linux-amd64` fájlt a Google
Drive-ján egy `YT2Aorg` nevű mappába, és az 1. lépésben válassza a `my file in Google Drive` értéket.

## Jó tudni

- A programot és a jegyzetfüzetet ugyanabból a mappából használja. Más ellenőrző összegű fájlt az 1. lépés nem indít el.
- Őrizze meg a listát a Google Drive-ján (3. lépés). A munkamenet bármikor véget érhet, és a következő így befejezi a
  megszakadt feltöltést. Azt is csak így tudja, hogy mit utasított el az archive.org.
- A 3. lépés nélkül várjon egy napot egy idő előtt véget ért munkamenet után, mielőtt ugyanazokat a hivatkozásokat újra
  használja. Az archive.org nem mindig mutatja rögtön az utolsó feltöltést, és a jegyzetfüzet másodszor is elküldené.
- Ha az archive.org elutasít egy feltöltést, a 4. lépés ugyanabban a munkamenetben nem küldi el újra. Egy későbbi munkamenet
  csak a 3. lépéssel tud az elutasításról. A 6. lépésben dönthet róla.
- A megszakadt feltöltés abban a gyűjteményben folytatódik, ahol elkezdődött, akkor is, ha Ön most mást választ. A
  jegyzetfüzet figyelmezteti: ami a `test_collection` gyűjteményben kezdődött, az onnan törlődik, ezért őrizze meg az eredetit.
- Ha egy webhely azt kérdezi, hogy Ön robot-e, a jegyzetfüzet békén hagyja, és megmondja, meddig. Ne próbálja megkerülni.
- Ami a `test_collection` gyűjteményben van, azt az archive.org körülbelül 30 nap után törli.
- A Google a Colabon tiltja a fájltárolást mások számára, a webkiszolgálókat, a távoli proxykat, és hogy valaki több fiókkal
  kerülje meg a korlátokat. Ebben a jegyzetfüzetben nincs ilyen, és nem is tart életben tétlen munkamenetet.

A program SHA-256 ellenőrző összege: `[[checksum]]`

## Ellenőrzőlista az első próbához az igazi Colabon

A jegyzetfüzeteket a Colab másolatával próbáltuk ki, nem a Google saját rendszerével. Vegyen egy rövid, saját videót, amelyet
nem kell megőriznie, és hagyja a gyűjteményt `test_collection` értéken.

- [ ] Az 1. lépés a fájlnézetbe húzott fájllal így végződik: „Kész”, és mutatja a verziót.
- [ ] A 2. lépés szerint a kulcsok be vannak töltve. Egyik kulcs sem látható az oldalon vagy a változók listájában (`{x}`, bal oldalon).
- [ ] A 3. lépés a `keep_list_in_drive` mezővel: a Google engedélyt kér, és a Saját meghajtón ott a `YT2Aorg` mappa.
- [ ] A 4. lépés mutatja a tervet. A `dry_run` jelölése nélkül feltölti a videót, és a hivatkozás megnyitja az elemet az archive.org-on.
- [ ] A 4. lépés még egyszer: a videó már fent van az archive.org-on, és semmi sem töltődik fel.
- [ ] Egy második, hosszabb videó feltöltése közben válassza ezt: *Futtatókörnyezet > Leválasztás és a futtatókörnyezet törlése*
      (*Runtime > Disconnect and delete runtime*). Egy új munkamenetben az 1., a 2., a 3., majd a 4. lépés üres links mezővel és
      `dry_run` nélkül befejezi ezt a feltöltést.
- [ ] Az 1. lépés egy másik munkamenetben a `my file in Google Drive` értékkel megtalálja ott a programot.
- [ ] Ha a YouTube megkérdezi, hogy Ön robot-e, a 4. lépés megmondja, mennyit kell várni. A Google számítógépein ez várható.
