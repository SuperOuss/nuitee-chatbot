import bot from './assets/bot.svg';
import user from './assets/user.svg';

const form = document.querySelector('form');
const chatContainer = document.querySelector('#chat-container');
const detailsPanel = document.querySelector('#details-panel');
const checkinInput = document.querySelector('#checkin-date');
const checkoutInput = document.querySelector('#checkout-date');
const dateStatus = document.querySelector('#date-status');

let loadInterval;
let selectedCheckin = null;
let selectedCheckout = null;


//# FUNCTIONS

// to show "..." while loading message from bot
const loader = (element) => {
  element.textContent = '';

  loadInterval = setInterval(() => {
    element.textContent += '.';

    if (element.textContent.length > 3) {
      element.textContent = '';
    }
  }, 300);
};
// Update date status indicator
const updateDateStatus = () => {
  if (checkinInput.value && checkoutInput.value) {
    selectedCheckin = checkinInput.value;
    selectedCheckout = checkoutInput.value;
    
    // Validate that checkout is after checkin
    if (new Date(selectedCheckout) <= new Date(selectedCheckin)) {
      dateStatus.textContent = 'Check-out must be after check-in';
      dateStatus.className = 'date-status missing';
      return;
    }
    
    const checkinFormatted = new Date(selectedCheckin).toLocaleDateString();
    const checkoutFormatted = new Date(selectedCheckout).toLocaleDateString();
    dateStatus.textContent = `${checkinFormatted} - ${checkoutFormatted}`;
    dateStatus.className = 'date-status set';
  } else {
    selectedCheckin = null;
    selectedCheckout = null;
    dateStatus.textContent = 'Check-in and check-out dates required for searches';
    dateStatus.className = 'date-status missing';
  }
};

// Listen for date changes
checkinInput.addEventListener('change', () => {
  // Set minimum checkout date to day after checkin
  if (checkinInput.value) {
    const checkinDate = new Date(checkinInput.value);
    checkinDate.setDate(checkinDate.getDate() + 1);
    checkoutInput.min = checkinDate.toISOString().split('T')[0];
    
    // If checkout is before or equal to checkin, clear it
    if (checkoutInput.value && new Date(checkoutInput.value) <= new Date(checkinInput.value)) {
      checkoutInput.value = '';
    }
  }
  updateDateStatus();
});

checkoutInput.addEventListener('change', updateDateStatus);

// Set minimum dates to today
const today = new Date().toISOString().split('T')[0];
checkinInput.min = today;

// Set minimum checkout to tomorrow initially
const tomorrow = new Date();
tomorrow.setDate(tomorrow.getDate() + 1);
checkoutInput.min = tomorrow.toISOString().split('T')[0];

//create new session
document.addEventListener('DOMContentLoaded', async function(event) {
  const apiUrl = await window.getApiUrl();
  fetch(`${apiUrl}/regenerate-session`, {
    method: 'GET',
    credentials: 'include'
  })
  .then(res => res.text())
  .catch(err => console.error('Error:', err));
  
  // Initialize date status
  updateDateStatus();
});

// to generate unique id for each bot message to be able to select it while loading
const generateUniqueID = () => {
  // use date to generate unique id
  const timestamp = new Date().getTime();

  // use random number to generate unique id
  const random = Math.floor(Math.random() * 1000000000);

  // combine both to generate unique id
  return `id-${timestamp}-${random}`;
};

// to show message letter by letter
const typeMessage = (message, element) => {
  const letters = message.split('');
  element.innerHTML = '';

  letters.forEach((letter, index) => {
    setTimeout(() => {
      element.innerHTML += letter === '\n' ? '<br>' : letter;
    }, 50 * index);
  });
};

// to show chat message by user or bot
const chatMessage = (isBot, msg, uniqueId) => {
  return `
    <article class="wrapper ${isBot && 'bot'}">
      <div class="chat">
        <div class="profile">
          <img src="${isBot ? bot : user}" alt="${isBot ? bot : user}" />
        </div>

        <div class="message" id="${uniqueId}">
          ${msg}
        </div>
      </div>
    </article>
    `;
};

const renderHotels = (hotels) => {
  const mainWrapper = document.getElementById('main-wrapper');
  
  detailsPanel.innerHTML = ''; // Clear previous results/placeholder

  if (!hotels || hotels.length === 0) {
    mainWrapper.classList.remove('split-view');
     return;
  }

  // Show the split view
  mainWrapper.classList.add('split-view');

  hotels.forEach(hotel => {
    console.log('Rendering hotel:', hotel); // Debug log
    const card = document.createElement('div');
    card.className = 'hotel-card';
    
    const imageUrl = hotel.main_photo || 'https://via.placeholder.com/300x200?text=No+Image';

    let pricesHtml = '';
    if (hotel.prices && Object.keys(hotel.prices).length > 0) {
      pricesHtml = `
        <div class="hotel-prices">
          <h4>Best Prices Found:</h4>
          <ul>
            ${Object.entries(hotel.prices).map(([provider, price]) => `
              <li>
                <span class="provider">${provider}</span>
                <span class="price">${price}</span>
              </li>
            `).join('')}
          </ul>
        </div>
      `;
    }

    let linkHtml = '';
    if (hotel.search_url) {
      linkHtml = `<a href="${hotel.search_url}" target="_blank" class="view-deal-btn">Check Rates</a>`;
    }

    card.innerHTML = `
      <div class="hotel-img-container">
        <img src="${imageUrl}" alt="${hotel.name}" class="hotel-image" onerror="this.src='https://via.placeholder.com/300x200?text=Image+Error'">
      </div>
      <div class="hotel-info">
        <h3 class="hotel-name">${hotel.name}</h3>
        <p class="hotel-city">${hotel.city}</p>
        ${pricesHtml}
        ${linkHtml}
      </div>
    `;
    detailsPanel.appendChild(card);
  });
};

// Parse dates from text (returns object with checkin and checkout)
const parseDatesFromText = (text) => {
  // Common date patterns
  const patterns = [
    /(\d{4})-(\d{2})-(\d{2})/g, // YYYY-MM-DD
    /(\d{1,2})\/(\d{1,2})\/(\d{4})/g, // MM/DD/YYYY
    /(\d{1,2})-(\d{1,2})-(\d{4})/g, // MM-DD-YYYY
    /(\d{1,2})\s+(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\s+(\d{4})/gi, // DD MMM YYYY
  ];
  
  const monthNames = ['jan', 'feb', 'mar', 'apr', 'may', 'jun', 'jul', 'aug', 'sep', 'oct', 'nov', 'dec'];
  const foundDates = [];
  
  // Try each pattern and collect all matches
  for (const pattern of patterns) {
    const matches = [...text.matchAll(pattern)];
    for (const match of matches) {
      let dateStr = null;
      
      if (pattern.source.includes('YYYY-MM-DD') || pattern.source.includes('\\d{4}') && match[0].includes('-') && match[0].length === 10) {
        // YYYY-MM-DD
        dateStr = match[0];
      } else if (match.length === 4) {
        // MM/DD/YYYY or MM-DD-YYYY or DD MMM YYYY
        if (pattern.source.includes('MMM') || pattern.source.includes('Jan|Feb')) {
          // DD MMM YYYY
          const day = match[1].padStart(2, '0');
          const monthIndex = monthNames.findIndex(m => m === match[2].toLowerCase().substring(0, 3));
          if (monthIndex >= 0) {
            const month = String(monthIndex + 1).padStart(2, '0');
            const year = match[3];
            dateStr = `${year}-${month}-${day}`;
          }
        } else {
          // MM/DD/YYYY or MM-DD-YYYY
          const month = match[1].padStart(2, '0');
          const day = match[2].padStart(2, '0');
          const year = match[3];
          dateStr = `${year}-${month}-${day}`;
        }
      }
      
      if (dateStr && !foundDates.includes(dateStr)) {
        foundDates.push(dateStr);
      }
    }
  }
  
  // Sort dates and return checkin (earlier) and checkout (later)
  foundDates.sort();
  
  if (foundDates.length >= 2) {
    return {
      checkin: foundDates[0],
      checkout: foundDates[1]
    };
  } else if (foundDates.length === 1) {
    return {
      checkin: foundDates[0],
      checkout: null
    };
  }
  
  return { checkin: null, checkout: null };
};

// Update date pickers if dates are found in response
const updateDatesFromResponse = (parsedDates) => {
  if (parsedDates) {
    if (parsedDates.checkin) {
      checkinInput.value = parsedDates.checkin;
    }
    if (parsedDates.checkout) {
      checkoutInput.value = parsedDates.checkout;
    }
    updateDateStatus();
  }
};

// to handle form submit
const handleSubmit = async (e) => {
  e.preventDefault();

  // get user's text
  const data = new FormData(form);
  const userPrompt = data.get('prompt');

  // Get current dates from date pickers (send as-is, let AI handle parsing)
  const currentCheckin = checkinInput.value || selectedCheckin;
  const currentCheckout = checkoutInput.value || selectedCheckout;

  // user's text
  chatContainer.innerHTML += chatMessage(false, userPrompt);
  form.reset();
  // Restore dates after reset (form.reset() clears all inputs including dates)
  if (currentCheckin) {
    checkinInput.value = currentCheckin;
  }
  if (currentCheckout) {
    checkoutInput.value = currentCheckout;
  }
  // Update checkout min if checkin was restored
  if (currentCheckin) {
    const checkinDate = new Date(currentCheckin);
    checkinDate.setDate(checkinDate.getDate() + 1);
    checkoutInput.min = checkinDate.toISOString().split('T')[0];
  }

  // bot's text
  const uniqueId = generateUniqueID();
  chatContainer.innerHTML += chatMessage(true, '', uniqueId);
  chatContainer.scrollTop = chatContainer.scrollHeight;

  // show "..." while loading message from bot
  const botMessageContainer = document.querySelector(`#${uniqueId}`);
  loader(botMessageContainer);

  // get bot's response from server
  const apiUrl = await window.getApiUrl();
  const response = await fetch(`${apiUrl}/`, {
    method: 'POST',
    credentials: 'include',
    headers: {
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({ 
      prompt: userPrompt,
      checkin: currentCheckin,
      checkout: currentCheckout
    }),
  });

  // remove "..." after loading message from bot
  clearInterval(loadInterval);
  botMessageContainer.textContent = '';

  // show bot's response letter by letter
  if (response.ok) {
    const botResponse = await response.json();
    typeMessage(botResponse.message.trim(), botMessageContainer);

    // Update dates if server parsed them from the message
    if (botResponse.parsedDates) {
      updateDatesFromResponse(botResponse.parsedDates);
    }

    renderHotels(botResponse.hotels);
  } else {
    const err = await response.text();
    botMessageContainer.textContent = 'Something went wrong. Please try again.';
    alert(err);
  }
};

//# EVENT LISTENERS

form.addEventListener('submit', handleSubmit);
form.addEventListener('keyup', (e) => {
  if (e.keyCode === 13) {
    handleSubmit(e);
  }
});
