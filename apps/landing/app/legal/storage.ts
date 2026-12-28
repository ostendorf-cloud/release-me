// Content, all rights reserved. See NOTICE.

import { product } from '../../shared/settings'

// What this site and its documentation store in the browser beyond the shared text about local
// storage. The German text is the binding one.
export const storageParagraphs = {
  'de-DE': [
    'Wenn Sie auf der Startseite eine Installationsart oder ein CI-System wählen, speichert Ihr Browser diese Wahl im lokalen Speicher unter dem Schlüssel „release_me_install“. Beim nächsten Besuch zeigt die Startseite diese Wahl wieder an. Die Wahl wird nicht an unseren Server gesendet.',
    `Diese Datenschutzerklärung gilt auch für die Dokumentation von ${product}. Dort legt Ihr Browser schon beim ersten Aufruf Einträge im lokalen Speicher an: unter „nuxt-color-mode“ die Farbdarstellung, unter „duxt:recent-pages“ die Adressen und Titel der zuletzt besuchten Seiten, die die Suche Ihnen wieder anbietet, und unter „duxt:announcements“ die Hinweise, die Sie geschlossen haben. Wenn Sie die Suche benutzen, speichert Ihr Browser außerdem den Inhalt der Dokumentation für die Suche unter „content_collection_docs“ und dessen Prüfsumme unter „content_checksum_docs“. Diese Einträge werden nicht an unseren Server gesendet. Sie können sie in den Einstellungen Ihres Browsers löschen. Die gewählte Sprache speichert die Dokumentation nicht, sie steht in der Adresse der Seite.`,
  ],
  'en-US': [
    'If you choose an installation method or a CI system on the start page, your browser stores this choice in its local storage under the key "release_me_install". On your next visit the start page shows this choice again. The choice is not sent to our server.',
    `This privacy policy also applies to the documentation of ${product}. There, your browser creates entries in its local storage on the first visit: the color scheme under "nuxt-color-mode", the addresses and titles of the pages you visited last, which the search offers you again, under "duxt:recent-pages", and the notices you have closed under "duxt:announcements". If you use the search, your browser also stores the content of the documentation for the search under "content_collection_docs" and its checksum under "content_checksum_docs". These entries are not sent to our server. You can delete them in the settings of your browser. The documentation does not store the language you choose, it is in the address of the page.`,
  ],
} as const
